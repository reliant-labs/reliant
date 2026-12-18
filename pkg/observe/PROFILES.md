# Continuous profiles: what is captured, and what it costs

## Defaults

| Profile          | Sample types                   | Default | Cadence                                         |
| ---------------- | ------------------------------ | ------- | ----------------------------------------------- |
| CPU              | `cpu`                          | on      | 5s window every cycle (5 min, jittered)         |
| Heap in-use      | `inuse_space`, `inuse_objects` | on      | every 2 h (`DefaultHeapInterval`)               |
| Heap allocations | `alloc_space`, `alloc_objects` | off     | with the heap snapshot, cumulative              |
| Goroutine        | `goroutine`                    | on      | with the heap, every 2 h (`goroutine_interval`) |
| Mutex            | `contentions`, `delay`         | off     | every cycle; mutex fraction 10 while on         |
| Block            | `contentions`, `delay`         | off     | every cycle; block rate 10µs while on           |

Beside the cadence, a process near its memory limit captures the heap and the
goroutine profile at once (below, "Memory-pressure snapshots").

Before this release the defaults were a 10s CPU window every minute and a heap
snapshot every 15 minutes. A consumer gets the new defaults by pinning the
release that ships them; `FORGE_PROFILES_CPU_INTERVAL=1m`,
`FORGE_PROFILES_CPU_DURATION=10s` and `FORGE_PROFILES_HEAP_INTERVAL=15m` bring
the old cadence back for one workload.

## Why these numbers (measured, 2026-10-26)

Every stored profile **sample** is one ClickHouse row that repeats its whole
stack: function names, file names, addresses, line numbers and the resource
attributes. In tenant zero's `otel_profiles` a row is about 4.5 KB uncompressed
whichever sample type it belongs to, and the bill counts uncompressed bytes of
new parts. So storage is `profiles x stacks per profile`, and a profile's stack
count depends on how many distinct stacks the window caught, not on the clock.

Production, fixed UTC window 2026-10-25 20:00 → 2026-10-26 20:00,
12 services and 45 instance IDs including rollout replacements (40 IDs excluding
trader's older-pin staging service; `otel_profiles`). Full reproducible breakdown:
control-plane `research/profile-volume-2026-10-26.md` and its TSVs.

| Sample type              | Rows/profile | Share of bytes (excluding one allocation-heavy staging service) |
| ------------------------ | -----------: | --------------------------------------------------------------: |
| `cpu`                    |          ~22 |                                                             55% |
| `inuse_space`/`_objects` |          ~73 |                                                             45% |

CPU was 14.7k profiles a day (one per pod per ~70s) and heap 1.8k. Heap
snapshots carry about 3.4x the rows of a CPU profile, so a heap every 15 min
costs about as much as a CPU profile every 70s. Both have to come down.

The earlier fix (alloc/goroutine off) was already in the 2.5 GiB/day measured
here; the 150 GiB billed in October is the era before it: allocation counters
were 90-97% of aggregate rows from 15 to 21 October (`profile_samples_1m`), and
the `reliant-temporal-worker` service was 57% of Oct 15–21 aggregate rows (all
types; aggregates discard replica identity).

CPU window: the sampler runs at 100 Hz of **on-CPU time**, not wall time.
A 10s wall window does not imply 1,000 samples: the worker averaged 86.65 CPU
ticks/profile, the API server 30.69, and most other services 2–11. A Bernoulli
thinning model keeps stack `c` with probability `1-(1-f)^c` for window fraction
`f`; at `f=0.5` it predicts **50–52%** of stored rows survive. This is a model,
not a measured 5s capture, and bursty workloads can differ. Fewer samples lose
rare stacks and trace links; they do not preserve every hot path by guarantee.

| Cadence                          | Fleet bytes/day (model) |   vs now |
| -------------------------------- | ----------------------: | -------: |
| Now: cpu 10s/70s, heap 15m       |                2.52 GiB |       1x |
| cpu 10s/5m, heap 15m             |                1.45 GiB |     1.7x |
| cpu 10s/5m, heap 10m             |                2.02 GiB |    1.25x |
| cpu 5s/5m, heap 1h               |                0.47 GiB |     5.3x |
| **cpu 5s/5m, heap 2h (default)** |            **0.33 GiB** | **7.6x** |
| cpu 5s/10m, heap 2h              |                0.25 GiB |    10.1x |

Per-series model: each instance's expanded logical row bytes are scaled by the
ratio of expected profile counts (`1 + span/period`, including the first capture)
and CPU by a conservative 0.52 thinning factor. These are **not billed bytes or
compressed disk bytes**: LowCardinality storage, part merges and compression
change those totals. Repeating with `byteSize(*)` over the fixed window gives
2.56 → 0.336 GiB (7.6x), roughly half CPU and half heap. Snapshot cost and restart
frequency matter; physical savings must be checked after rollout. Heap exports
two sample-type profiles per capture (one per inuse type), not twice as many
captures. The old cumulative-allocation era is excluded from this forecast.

Why the chosen point (5s every 5 min, heap every 2 h, raw retention 24h):

- A 5 min cycle is 12 CPU profiles an hour per pod: any flamegraph over an hour
  or more still has ~60 s of samples, and the per-minute aggregate behind range
  flamegraphs is read over days. This is sparse coverage, not a continuous
  recording: a brief incident or a specific trace may have no samples at all.
  Raw trace-linked samples that were captured remain available for 24h.
- Heap changes slowly. A snapshot every two hours is 12 points a day per pod,
  enough to see sustained growth and leaks, but it can miss short-lived spikes.
  A new process includes heap on its first jittered cycle (roughly 1–5 minutes
  after startup), rather than waiting two hours.
- Raw retention sets the bytes held, not the bytes billed. Raw only serves
  `--trace` lookups and short-range reads; ranges read the 30-day aggregates.

How the comparable tools default: Datadog's Go profiler uploads every **60s**
with a CPU window of **60s** (`DefaultPeriod`, `DefaultDuration`) and heap on
by default; mutex and block are off ("we do not recommend enabling" block).
[Pyroscope Go](https://github.com/grafana/pyroscope-go/blob/main/session.go)
defaults to 15s uploads, CPU at 100 Hz and delta heap/block/mutex collectors.
[Grafana Alloy's `pyroscope.scrape`](https://grafana.com/docs/alloy/latest/reference/components/pyroscope/pyroscope.scrape/)
scrapes every **15s** with a 14s delta window; Alloy is Grafana's collector for
Pyroscope, not a third independent profiler. The OSS Pyroscope server's
`retention_period` defaults to 31d. These differ in representation and storage;
we have not measured a cross-vendor bytes/profile multiplier. Datadog's defaults
are in [dd-trace-go options.go](https://github.com/DataDog/dd-trace-go/blob/main/profiler/options.go).
For a temporary incident investigation, override the cadence or capture an
on-demand pprof instead of expecting sparse defaults to catch a short spike.

`ProfilesConfig` sets a binary's own selection; the `FORGE_PROFILES*`
variables win over it. A forge workload's `profiling` block (KCL,
`forge.Profiling`) renders `FORGE_PROFILES`, `FORGE_PROFILES_HEAP_INTERVAL` and,
when set, `goroutine_interval` as `FORGE_PROFILES_GOROUTINE_INTERVAL` and
`memory_pressure_percent` as `FORGE_PROFILES_MEMORY_PRESSURE`, so one
service can turn a type on, or the heap cadence up, for a while without a code
change.
Invalid values are logged and ignored; they never stop the service.

| Variable                            | Value                                                                                                                      | Rendered by                                    |
| ----------------------------------- | -------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------- |
| `FORGE_PROFILES`                    | the types, comma-separated (`cpu,heap,alloc`), or `none`                                                                   | `profiling`                                    |
| `FORGE_PROFILES_HEAP_INTERVAL`      | Go duration between heap snapshots                                                                                         | `profiling`                                    |
| `FORGE_PROFILES_GOROUTINE_INTERVAL` | Go duration between goroutine profiles; unset follows the heap for default types, every cycle for explicit type selections | `profiling.goroutine_interval`                 |
| `FORGE_PROFILES_CPU_INTERVAL`       | Go duration between capture cycles, at least 30s                                                                           | the workload's `env`                           |
| `FORGE_PROFILES_CPU_DURATION`       | Go duration of each CPU window, 1s to half the cycle                                                                       | the workload's `env`                           |
| `FORGE_PROFILES_PGO`                | `on` (default) or `off`: whether CPU samples carry the PGO start lines (below)                                             | `off` when the binary's build has PGO disabled |
| `FORGE_PROFILES_MEMORY_PRESSURE`    | share of the memory limit that triggers a pressure capture: `0.8`, `80%`, or `off`                                         | `profiling.memory_pressure_percent`            |

Mutex and block sampling rates are set only while those profiles are selected,
and put back when the profiler stops.

The first cycle always takes a heap snapshot and a goroutine profile, so a
new process is visible at once. A failed delivery of either is retried on the
next cycle rather than waiting another interval.

## Memory-pressure snapshots

The 2 h heap cadence misses most spikes that end in an OOM kill (control-plane
#5332 was root-caused from a snapshot that happened to land 4 minutes before
the kill). So while the profiler runs, a monitor (`profiles_pressure.go`)
reads the process's memory every 2 s against its limit:

- the cgroup v2 `memory.max` (`max` is none), against the cgroup's working set
  (`memory.current` minus `inactive_file`, what the kubelet and the OOM killer
  watch), read through `pkg/resmetrics`;
- `GOMEMLIMIT` (`debug.SetMemoryLimit(-1)`; unset is none), against the memory
  the Go runtime has mapped and not released.

When both are set, the one the process is nearer as a share of its limit is
compared (usually GOMEMLIMIT, which forge renders at 90% of the container
limit; the cgroup when non-Go memory fills it). With no limit known at start
the monitor does not run.

When use crosses the threshold (`FORGE_PROFILES_MEMORY_PRESSURE`,
`ProfilesConfig.MemoryPressure`; default 80%), it captures at once the heap
snapshot (when `heap` or `alloc` is selected) and the goroutine profile (when
`goroutine` is), and delivers them with three profile-level attributes, stored
in `ProfileAttributes`:

| Attribute                  | Value                                                                  |
| -------------------------- | ---------------------------------------------------------------------- |
| `forge.profile.trigger`    | `memory_pressure` (absent on periodic captures: read it as `interval`) |
| `forge.memory.usage_bytes` | decimal bytes in use when it fired                                     |
| `forge.memory.limit_bytes` | decimal limit it was compared against                                  |

The rate limit is deterministic (`pressureGate`, unit-tested on a fake clock):

- one capture per crossing; within the same episode another only once use has
  risen a further 10% of the limit above the last capture (80% → 90% → 100%);
- the episode ends when use falls below the threshold minus 10 percentage points
  (hysteresis), capped at half the threshold so low thresholds can reset;
- at least 30 s between pressure captures, at most 6 an hour;
- a capture that could not be delivered (collector unreachable: probed first,
  as every cycle is) spaces the next try by 30 s and is not counted, so the
  crossing is still captured once the collector answers.

It never moves the periodic heap cadence, forces no GC (the heap profile is as
of the last completed GC, which near a memory limit is recent), and like the
cycle loop runs on its own goroutine with panics recovered. A pressure capture
costs what a periodic heap and goroutine capture costs, at most 6 times an
hour and only under pressure.

Verified in a container (`docker run --memory=512m`, test binary allocating
32 MiB a second): captured at a 447,889,408-byte working set of a 536,870,912
limit (83%); with `GOMEMLIMIT=460MiB` as well, at 420 MB of Go-mapped memory
against the 482,344,960-byte GOMEMLIMIT.

## Goroutine profiles: on, and what they cost

A goroutine profile is every goroutine's stack, grouped: one stored row per
distinct (stack, pprof labels) pair, so 300 goroutines parked at 30 call sites
are about 30 rows, but each request goroutine that carries trace labels is its
own row. It is what a leak, a pile-up behind a lock or a stuck dependency
looks like, and it costs no runtime overhead between captures, so it is on by
default, **taken with the heap snapshot** (every `heap_interval`, 2 h, in the
same cycle) and on memory pressure. `goroutine_interval`
(`FORGE_PROFILES_GOROUTINE_INTERVAL`, `ProfilesConfig.GoroutineInterval`)
gives it its own cadence: the capture cycle (`"5m"`) takes it every cycle,
which was the cadence when goroutine was opt-in. Explicit type selections
(`ProfilesConfig.Types`, `FORGE_PROFILES`, including a KCL `profiling` block)
keep that every-cycle cadence unless a goroutine interval is supplied; only
implicit default types follow the heap. `goroutine = False` in a
workload's `profiling`, or a `FORGE_PROFILES` without it, turns it off.

Measured (`TestGoroutineVolumeEvidence`, a real runtime capture): 302
goroutines, 30 parked stacks and 20 trace-labelled ones, became **52 rows**, a
4.0 KB OTLP request, 1.8 KB gzipped (what the sender posts).

Production, 2026-12-17, 24 h of `otel_profiles` (every service, no goroutine
profiles today): 210,382 rows, 1,075 MiB logical (`byteSize`), 4,436 CPU
cycles and **357 heap snapshots**, more than the nominal 4,436 / 24 = 185
because every process start takes one at once. Goroutine follows the heap,
restarts included, so it adds about 357 profiles a day. Rows per profile is
the number of distinct stacks, bounded by the goroutine count
(`go.goroutine.count`, 17 to 465 on average per service):

| Rows per goroutine profile                            | Default: rows/day | vs today's rows | Logical bytes/day | Every cycle (`goroutine_interval = "5m"`) |
| ----------------------------------------------------- | ----------------: | --------------: | ----------------: | ----------------------------------------: |
| Ceiling: one row per goroutine                        |           ~55,000 |            +26% |  ~0.12 GiB (+12%) |                    686,000 rows, ~1.5 GiB |
| Trader's `api` ratio (Oct: 13 rows for 27 goroutines) |           ~26,600 |            +13% |   ~0.06 GiB (+6%) |                   331,000 rows, ~0.74 GiB |
| The fixture's ratio (52 rows for 302 goroutines)      |            ~9,500 |           +4.5% |   ~0.02 GiB (+2%) |                   118,000 rows, ~0.27 GiB |

Logical bytes use 2.4 KB a row: in the October measurement a goroutine row was
half a live-heap row of the same service (1,548 vs 3,036 bytes; control-plane
`research/profile-volume-2026-10-26/raw-service-type.tsv`), and today's heap
rows are ~4.8 KB. So the default costs **+2% to +6% of today's profile bytes**
(0.02–0.06 GiB/day logical over 1.05), +12% at the ceiling. At the nominal
1/24 of the every-cycle cadence (a fleet that never restarts) it is half that,
+1% to +3%. Every cycle would be +25% to +70%, which is why continuous capture
is a per-workload opt-in. These are logical sizes, not billed or compressed
bytes; check the real figure after rollout.

Memory-pressure captures come on top: at most 6 an hour per process, only
while it is near its limit, each one heap snapshot (two sample-type profiles,
~150 rows each in production today) and one goroutine profile. A healthy fleet
takes none.

## Why allocation counters are off

Go heap pprof has four useful types:

- `alloc_objects/count`, `alloc_space/bytes`: cumulative lifetime allocation
  counters. Old allocation sites remain present after their objects are freed.
- `inuse_objects/count`, `inuse_space/bytes`: current live-heap gauges (as of the
  runtime's sampled heap accounting), not allocation deltas.

Because the allocation counters are cumulative, every snapshot repeats every
allocation site the process has ever had, so a snapshot's size grows with
uptime. Measured in a production ClickHouse (2026-10-20, 48h window,
254.6 M raw rows, the previous default of every heap type every minute):

| Sample type                     | Share of rows | Share of uncompressed bytes (6h) |
| ------------------------------- | ------------: | -------------------------------: |
| `alloc_space` + `alloc_objects` |         97.7% |                            99.2% |
| `inuse_space` + `inuse_objects` |          1.5% |                             0.6% |
| `goroutine`                     |          0.6% |                             0.1% |
| `cpu`                           |          0.2% |                             0.1% |

One service's allocation profile grew from about 11,400 to 39,200 rows per
snapshot over its first 8 hours of uptime; its live-heap, goroutine and CPU
profiles stayed flat (75–93, 56–59 and under 110 rows). That one service's
allocation counters alone were 68.6% of all rows.

Applied to that window, the new defaults (CPU unchanged, the live heap at a
fifteenth of the rate, no allocation or goroutine profiles) keep about 0.69 M of
the 254.6 M rows: **−99.7% rows, −99.9% uncompressed bytes**.

When allocation counters are opted in they stay cumulative, at the heap
cadence. They are not converted to deltas:

- **Allocation deltas** would avoid repeating unchanged counters, but cannot
  silently reuse cumulative sample-type names or queries. The pinned OTLP
  translator/pdata has no temporality field; existing readers sum profile
  samples. A correct delta design needs explicit interval/representation, reset
  handling, delivery/loss semantics and matching query/storage changes. Applying
  subtraction to in-use gauges would instead produce signed heap changes, no
  longer a live-heap snapshot.
- **Top-N, or dropping unchanged snapshots** loses valid information or makes
  time-window queries depend on samples outside their window. Value-based
  deduplication across distinct capture times is also incorrect.

## How a snapshot is converted

The converter preserves every exported type's totals, units, period, timestamp
and trace links. It removes a sample only when **all values of that individual
OTLP sample type are zero**, after attaching links in the original pprof order.
Signed nonzero values remain valid. A dead live-heap stack can still have large
allocation counters; it must not be dropped from alloc profiles. CPU's redundant
`samples/count` type is dropped.

When the heap's unselected types are dropped (the default drops `alloc_*`), a
stack that is zero in every kept type is removed before conversion, and with it
the locations, functions and strings only it referenced. Without that, a
live-heap snapshot would still carry the dictionary of every allocation site
the process ever had.

Retrying the same captured payload leaves profile IDs/values unchanged. The
sender adds no retry loop or server-side deduplication guarantee.

## Measured fixture, not a production forecast

`TestHeapVolumeEvidence` simulates 60 one-minute heap snapshots with 1,000→1,590
historical allocation stacks, 24 frames each, ~1% live and an entirely zero
stack. Per-type totals and identity/link behavior are checked separately in
`TestHeapSparseSnapshotsPreserveSemantics`,
`TestHeapLiveOnlyKeepsTotalsAndShrinksTheDictionary` and
`TestProfileRetryKeepsIdentityAndRows`.

| One simulated hour of heap snapshots                             |    Rows | Uncompressed OTLP protobuf bytes |
| ---------------------------------------------------------------- | ------: | -------------------------------: |
| Legacy converter, every heap type every minute                   | 310,800 |                        9,067,104 |
| Previous default: sparse converter, every heap type every minute | 156,888 |                        7,847,028 |
| `alloc` opted in: every heap type every 15 min                   |   9,892 |                          493,954 |
| Default: live heap every 15 min                                  |     100 |                            5,895 |

The default keeps 0.06% of the previous default's heap rows and 0.08% of its
wire bytes. The fixture's live share (1%) is close to production's (the
`inuse_*` rows were 1.5% of all rows), so its row ratio and the measured
production ratio agree. These are not ClickHouse logical row widths, compressed
disk occupancy or NewPart accounting bytes; repeated stack/resource expansion
can make database savings differ.

Production's ~7% exact duplicate excess remains unexplained. An ambiguous
successful write followed by a retry can still create duplicates downstream.
The transport replay test proves identical payload/IDs, not exactly-once storage.

## PGO start lines

Go's profile-guided optimization keys a call edge on (caller, the call's line
minus the caller's `Function.StartLine`, callee). The collector's ClickHouse
exporter stores `FunctionNames`, `FileNames` and `LineNumbers` per frame but
drops start lines, and its flat arrays lose where one location ends and the
next begins. So every **CPU** sample carries two attributes (`profiles_pgo.go`),
which `profiles-schema.sql`'s `profile_pgo_edges_mv` (and the control plane's
tenant schema) read:

| Attribute                   | Value                                                                                                                                                                                |
| --------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `forge.profile.start_lines` | One decimal per stored frame, comma-separated, in `FunctionNames` order: locations leaf first, each location's lines inlinee first, a line-less location as one `0`. Unknown is `0`. |
| `forge.profile.leaf_frames` | How many of those frames belong to the stack's first two locations. Go's PGO graph counts edges only there (`internal/profile` `NewGraph`).                                          |

Heap, goroutine, mutex and block samples carry neither. `FORGE_PROFILES_PGO=off`
leaves both off CPU samples too. The KCL render sets it for every workload whose
binary builds with `pgo = forge.PGO {enabled = False}`: nothing reads the start
lines of a binary that is never built with a profile, and they are about a
quarter of a CPU profile's gzipped wire size (below).

The translator sorts each location's lines by line number, which scrambled an
inlined function and the caller it was inlined into. The converter restores
pprof's order (inlinee first, which OTLP specifies too) before export, so the
attributes, `FunctionNames` and flamegraphs agree. Stacks with inlined frames
got a new `StackHash` once with that change.

Measured, 2026-11-18: three real 5s CPU profiles of a 4-goroutine JSON, regexp,
sort and gzip workload (366-436 stored rows each, ~10.7 frames a row):

| Cost                                        |                  Without |                   With |
| ------------------------------------------- | -----------------------: | ---------------------: |
| OTLP request, protobuf                      | 42.3-46.7 KB per profile | 60.5-67.7 KB (+43-45%) |
| OTLP request, gzip (what the sender posts)  | 19.9-21.8 KB per profile | 24.8-27.2 KB (+24-25%) |
| `SampleAttributes` per stored row (logical) |                  0 bytes |              ~95 bytes |

The wire share is large because nearly every sample is a distinct stack, and
each distinct stack adds one attribute string to the dictionary, while names
and lines are already deduplicated there. Storage is what is billed: ~95 bytes
on a ~4.5 KB row is about 2% of CPU rows and under 1% of all profile bytes at
the default cadence (CPU is about half the bytes). These are logical sizes,
not compressed disk bytes.
