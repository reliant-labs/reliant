"""
Forge KCL — the telemetry a forge.KeyValueStore is watched with by default.

forge.Telemetry ships no per-system preset (kcl/telemetry.k), and a
ManagedDatabase is one exception (kcl/database_telemetry.k). A key-value
store is the second, for the same reason: forge IS the vendor. It renders
the store itself (pkg/deploy RenderManagedKeyValueStore: a one-pod Valkey
StatefulSet with a redis_exporter sidecar; on forge.OnHosted the control
plane renders the same objects), so the exporter port, the pod labels and
the log shape are facts of what forge renders. The default is an ordinary
forge.Telemetry: the same targets, collectors, system dashboard, default
alerts and declared dashboards any system gets.

    key_value_store_telemetry(name, mode, env)
        the default Telemetry of one store: its exporter (`metrics`, 9121)
        with a bounded allow list, the Valkey container's logs, a tcp check
        on the store's port (`valkey`, 6379), a dashboard, and alert rules
        for what a store fails by (below)

Per store (kcl/schema.k KeyValueStore):

    telemetry = forge.Telemetry {...}             replaces the default
    default_telemetry = False                     turns the default off

To extend the default, start from it and keep its alerts, since a `|` over
a list merges index by index:

    _d = forge.key_value_store_telemetry("queue", "durable", "prod")
    telemetry = _d | {alerts = _d.alerts + [_mine]}

Only a store on forge.OnCluster or forge.OnHosted has an exporter to
scrape; a store on the dev compose Valkey or on forge.KeyValueStoreExternal
gets no default.

The default alerts (labelled service = `<name>-valkey`, named for the store
with hyphens encoded as underscores (`job-queue` raises `Job_queueValkeyDown`):

    <Store>ValkeyDown                 critical  the exporter reaches no Valkey
                                                (redis_up 0) for 5m
    <Store>ValkeyRejectingConnections warning   connections refused at maxclients
    durable only:
    <Store>ValkeyMemoryNearMax        critical  memory used above 90% of
                                                maxmemory: a durable store
                                                never evicts, so writes are
                                                about to be refused
    <Store>ValkeyWritesRefused        critical  writes refused with OOM
    <Store>ValkeyPersistenceFailing   critical  the last AOF write, AOF
                                                rewrite or RDB save failed

A cache evicts by design, so its evictions and a full memory are plotted,
never alerted on. The store is a single node: there is no replication to
watch.

Nothing here admits the collector with a NetworkPolicy (network_policy is
unset, "auto", which renders none for a store): a NetworkPolicy selecting
the pod would deny every client of the store. When the store's namespace
already denies ingress, admit the collector on 9121 and 6379 yourself, or
set `network_policy = True` in an override.
"""

import .dashspec

# The ports a store's pod serves, by the names its Telemetry may use: the
# redis_exporter sidecar and Valkey itself (pkg/deploy KeyValueStoreMetricsPort,
# KeyValueStorePort).
KEY_VALUE_STORE_PORTS: {str:int} = {"metrics": 9121, "valkey": 6379}

# The series a store's default scrape keeps (RE2, anchored), as
# redis_exporter names them: availability, memory against maxmemory,
# clients, throughput, hits and misses, keys, evictions, error replies by
# type (OOM is a refused write), and AOF / RDB persistence status. Extend it:
# `allow = forge.KEY_VALUE_STORE_METRICS_ALLOW + "|redis_latency_.*"`.
KEY_VALUE_STORE_METRICS_ALLOW: str = "redis_(up|uptime_in_seconds)" \
    + "|redis_(memory_used_bytes|memory_max_bytes|memory_used_peak_bytes|mem_fragmentation_ratio)" \
    + "|redis_(connected_clients|blocked_clients|rejected_connections_total)" \
    + "|redis_(commands_processed_total|commands_duration_seconds_total|keyspace_hits_total|keyspace_misses_total|db_keys)" \
    + "|redis_(evicted_keys_total|expired_keys_total|errors_total)" \
    + "|redis_(rdb_last_bgsave_status|rdb_changes_since_last_save|rdb_last_save_timestamp_seconds|rdb_bgsave_in_progress)" \
    + "|redis_(aof_enabled|aof_last_write_status|aof_last_bgrewrite_status|aof_rewrite_in_progress)"

# A store's series are a few per command and per error type, never per key.
_KVS_SAMPLE_LIMIT = 1000

# Valkey's log line: `<pid>:<role> <dd Mon yyyy hh:mm:ss.mmm> <level> <msg>`,
# role X sentinel, C a forked child (an RDB save, an AOF rewrite), S replica,
# M primary; level `.` debug, `-` verbose, `*` notice, `#` warning.
_VALKEY_LOG_RE = r"^(?P<pid>\d+):(?P<role>[XCSM]) (?P<ts>\d{2} [A-Z][a-z]{2} \d{4} \d{2}:\d{2}:\d{2}\.\d{3}) (?P<lvl>[-.*#]) (?P<msg>.*)$"

_VALKEY_LEVEL: {str:[str]} = {
    debug = [".", "-"]
    info = ["*"]
    warn = ["#"]
}

# The service.name a store's signals carry by default.
key_value_store_service_name = lambda name: str -> str {
    "${name}-valkey"
}

# Encode each hyphen as an underscore (not allowed in store names), retaining
# every separator and digit so distinct RFC-1123 names cannot collide.
_kvs_alert_prefix = lambda name: str -> str {
    name[:1].upper() + name[1:].replace("-", "_") + "Valkey"
}

_kvs_env_filter = lambda -> [dashspec.Filter] {
    [dashspec.Filter {id = "env", label = "deployment.environment.name", field = "deployment.environment.name"}]
}

# A metrics panel over one service.
_kvs_panel = lambda svc: str, id: str, title: str, description: str, series: [dashspec.Series], unit: str, section: str, width: int = 12 -> dashspec.Panel {
    dashspec.Panel {
        id = id
        title = title
        description = description
        kind = "line"
        signal = "metrics"
        where = [dashspec.Predicate {field = "service.name", op = "eq", value = svc}]
        series = series
        unit = unit if unit else Undefined
        width = width
        height = 7
        section = section
    }
}

_kvs_oom = [dashspec.Predicate {field = "metric.attr.err", op = "eq", value = "OOM"}]

_key_value_store_dashboard = lambda svc: str, name: str, durable: bool -> dashspec.Dashboard {
    dashspec.Dashboard {
        id = svc
        title = "Valkey: ${name}"
        description = "The Valkey of the key-value store ${name} (" + ("durable: AOF and snapshots, never evicts" if durable else "cache: no persistence, evicts the least recently used key") + "): availability, memory against maxmemory, clients, throughput and persistence. Its logs, scrape health and resources are on its system dashboard."
        group = "platform"
        tags = ["valkey", "key-value-store"]
        filters = _kvs_env_filter()
        sections = [
            dashspec.Section {id = "health", title = "Health"}
            dashspec.Section {id = "memory", title = "Memory"}
            dashspec.Section {id = "load", title = "Load"}
            dashspec.Section {id = "persistence", title = "Persistence"}
        ]
        panels = [
            _kvs_panel(svc, "up", "Valkey up", "1 while the exporter reaches Valkey, 0 when it does not.", \
                [dashspec.gauge("up", "redis_up", "min")], "", "health")
            _kvs_panel(svc, "clients", "Clients", "Connected clients, and those blocked in a blocking call (BRPOP, BLMOVE, XREAD BLOCK): a queue's idle workers wait there.", \
                [dashspec.gauge("connected", "redis_connected_clients", "max"), dashspec.gauge("blocked", "redis_blocked_clients", "max")], "count", "health")
            _kvs_panel(svc, "rejected", "Rejected connections / s", "Connections refused because the store is at maxclients.", \
                [dashspec.rate("rejected", "redis_rejected_connections_total")], "count", "health")
            _kvs_panel(svc, "memory", "Memory used vs maxmemory", "Memory Valkey uses against its maxmemory. " + ("A durable store never evicts: at maxmemory it refuses writes." if durable else "A cache at maxmemory evicts the least recently used keys."), \
                [dashspec.gauge("used", "redis_memory_used_bytes", "max"), dashspec.gauge("maxmemory", "redis_memory_max_bytes", "max")], "bytes", "memory")
            _kvs_panel(svc, "evictions", "Evicted keys / s", "Keys evicted to stay under maxmemory. Expected in a cache; a durable store never evicts.", \
                [dashspec.rate("evicted", "redis_evicted_keys_total")], "count", "memory")
            _kvs_panel(svc, "oom", "Writes refused (OOM) / s", "Commands refused because memory is at maxmemory. Each is a write the app saw fail: in a queue, a job not enqueued.", \
                [dashspec.rate("refused", "redis_errors_total", _kvs_oom)], "count", "memory")
            _kvs_panel(svc, "fragmentation", "Fragmentation ratio", "Resident memory over the memory Valkey allocated. Well above 1.5 is memory lost to fragmentation.", \
                [dashspec.gauge("ratio", "redis_mem_fragmentation_ratio", "max")], "", "memory")
            _kvs_panel(svc, "commands", "Commands / s", "Commands processed per second.", \
                [dashspec.rate("commands", "redis_commands_processed_total")], "count", "load")
            _kvs_panel(svc, "hits", "Keyspace hits and misses / s", "Reads that found their key, and those that did not. A cache's hit ratio is hits over both.", \
                [dashspec.rate("hits", "redis_keyspace_hits_total"), dashspec.rate("misses", "redis_keyspace_misses_total")], "count", "load")
            _kvs_panel(svc, "keys", "Keys", "Keys held, and keys expired per second.", \
                [dashspec.gauge("keys", "redis_db_keys", "sum"), dashspec.rate("expired", "redis_expired_keys_total")], "count", "load")
            _kvs_panel(svc, "persistence-status", "Last save status", "1 when the last AOF write, AOF rewrite and RDB snapshot succeeded, 0 when one failed. A cache persists nothing.", \
                [dashspec.gauge("aof write", "redis_aof_last_write_status", "min"), dashspec.gauge("aof rewrite", "redis_aof_last_bgrewrite_status", "min"), dashspec.gauge("rdb save", "redis_rdb_last_bgsave_status", "min")], "", "persistence")
            _kvs_panel(svc, "unsaved", "Changes since last snapshot", "Writes not yet in an RDB snapshot (the AOF holds them in a durable store).", \
                [dashspec.gauge("changes", "redis_rdb_changes_since_last_save", "max")], "count", "persistence")
        ]
    }
}

# The env condition of a default rule: a store's signals carry the env's
# name, and two envs of one project may each run a store of the same name.
_kvs_env_cond = lambda env: str -> str {
    "\n  AND ResourceAttributes['deployment.environment.name'] = '${env}'" if env else ""
}

# The newest value of each gauge of `metrics`, per instance, over the last 5
# minutes, kept where `having` holds.
_kvs_gauge_sql = lambda svc: str, env: str, metrics: [str], having: str -> str {
    _in = ", ".join(["'${m}'" for m in metrics])
    _env = _kvs_env_cond(env)
    """SELECT ResourceAttributes['service.instance.id'] AS instance,
       MetricName AS metric,
       argMax(Value, TimeUnix) AS value
FROM otel_metrics_gauge
WHERE ServiceName = '${svc}'
  AND MetricName IN (${_in})
  AND TimeUnix >= now() - INTERVAL 5 MINUTE${_env}
GROUP BY instance, metric
HAVING ${having}
ORDER BY instance, metric"""
}

# How much counter `metric` grew in the last 10 minutes, per instance: its
# successive positive deltas, counting each post-reset value from 0. A series
# first seen in the window counts from 0 (Valkey reports an error type only
# once it occurred). Pre-window samples establish the baseline only.
_kvs_increase_sql = lambda svc: str, env: str, metric: str, cond: str -> str {
    _env = _kvs_env_cond(env).replace("\n", "\n    ")
    """WITH s AS (
    SELECT ResourceAttributes['service.instance.id'] AS instance, TimeUnix AS t, Value AS v
    FROM otel_metrics_sum
    WHERE ServiceName = '${svc}'
      AND MetricName = '${metric}'${cond}
      AND TimeUnix >= now() - INTERVAL 70 MINUTE${_env}
)
SELECT instance, sum(if(v >= prev_v, v - prev_v, v)) AS value
FROM (
    SELECT instance, t, v,
           lagInFrame(v, 1, 0) OVER (PARTITION BY instance ORDER BY t
               ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS prev_v
    FROM s
)
WHERE t >= now() - INTERVAL 10 MINUTE
GROUP BY instance
HAVING value > 0
ORDER BY instance"""
}

# Memory used over maxmemory, per instance, when above 90%.
_kvs_memory_sql = lambda svc: str, env: str -> str {
    _env = _kvs_env_cond(env).replace("\n", "\n    ")
    """SELECT instance, used / maxmemory AS value
FROM (
    SELECT ResourceAttributes['service.instance.id'] AS instance,
           argMaxIf(Value, TimeUnix, MetricName = 'redis_memory_used_bytes') AS used,
           argMaxIf(Value, TimeUnix, MetricName = 'redis_memory_max_bytes') AS maxmemory
    FROM otel_metrics_gauge
    WHERE ServiceName = '${svc}'
      AND MetricName IN ('redis_memory_used_bytes', 'redis_memory_max_bytes')
      AND TimeUnix >= now() - INTERVAL 5 MINUTE${_env}
    GROUP BY instance
)
WHERE maxmemory > 0 AND used / maxmemory > 0.9
ORDER BY instance"""
}

# The default alert rules of a store (see the module docstring).
_kvs_alerts = lambda name: str, svc: str, durable: bool, env: str -> [AlertRule] {
    _p = _kvs_alert_prefix(name)
    [
        AlertRule {
            alert = "${_p}Down"
            expr = _kvs_gauge_sql(svc, env, ["redis_up"], "value = 0")
            labels = {severity = "critical"}
            annotations = {
                summary = "Key-value store ${name} is down: its exporter reaches no Valkey"
                description = "redis_up has been 0 for 5 minutes on {{ $labels.instance }}. Every client of the store fails until Valkey is back: check the pod's events and the valkey container's logs."
            }
        }
        AlertRule {
            alert = "${_p}RejectingConnections"
            expr = _kvs_increase_sql(svc, env, "redis_rejected_connections_total", "")
            $for = "1m"
            labels = {severity = "warning"}
            annotations = {
                summary = "Key-value store ${name} refused {{ $value }} connections in 10 minutes"
                description = "Valkey is at maxclients. A client leaking connections (a pool per request, a worker that never closes one) is the usual cause."
            }
        }
    ] + ([
        AlertRule {
            alert = "${_p}MemoryNearMax"
            expr = _kvs_memory_sql(svc, env)
            labels = {severity = "critical"}
            annotations = {
                summary = "Key-value store ${name} is at {{ printf \"%.0f\" (mulf $value 100) }}% of its maxmemory"
                description = "A durable store never evicts: when memory reaches maxmemory, Valkey refuses every write (OOM), and a queue stops taking jobs. Drain or expire keys, or raise memory_mib."
            }
        }
        AlertRule {
            alert = "${_p}WritesRefused"
            expr = _kvs_increase_sql(svc, env, "redis_errors_total", "\n      AND Attributes['err'] = 'OOM'")
            $for = "1m"
            labels = {severity = "critical"}
            annotations = {
                summary = "Key-value store ${name} refused {{ $value }} writes (OOM) in 10 minutes"
                description = "The store is at maxmemory and, being durable, refuses writes rather than evict a key: each refusal is a write the app saw fail. Drain or expire keys, or raise memory_mib."
            }
        }
        AlertRule {
            alert = "${_p}PersistenceFailing"
            expr = _kvs_gauge_sql(svc, env, ["redis_aof_last_write_status", "redis_aof_last_bgrewrite_status", "redis_rdb_last_bgsave_status"], "value = 0")
            labels = {severity = "critical"}
            annotations = {
                summary = "Key-value store ${name}: {{ $labels.metric }} reports a failure"
                description = "The last AOF write, AOF rewrite or RDB snapshot failed, so writes since may not survive a restart, and Valkey refuses writes while a save keeps failing. A full volume is the usual cause: raise storage_gib, and read the valkey container's logs."
            }
        }
    ] if durable else [])
}

key_value_store_telemetry = lambda name: str, mode: str = "durable", env: str = "", metrics: bool = True, logs: bool = True, alerts: bool = True -> Telemetry {
    """The Telemetry a forge.KeyValueStore named `name` gets when it declares
    none: its redis_exporter sidecar (`metrics`, 9121) with a bounded allow
    list, the Valkey container's logs (`<pid>:<role> <time> <level> <msg>`),
    a tcp check on the store (`valkey`, 6379), a dashboard, and the default
    alert rules for `mode` ("durable" or "cache"), each scoped to env `env`
    (every env when empty). Replace it with your own.

    metrics = False leaves out the scrape, the check, the dashboard and the
    alerts, logs = False the log parse, and alerts = False the rules: forge
    passes the env's observability, so a default never declares a signal the
    env does not ship, nor alerts in an env that evaluates none."""
    _svc = key_value_store_service_name(name)
    _durable = mode == "durable"
    Telemetry {
        service_name = _svc
        # The pod's Valkey container (beside it: the exporter sidecar, and
        # the init container that writes the ACL file).
        container = "valkey"
        metrics = [MetricsScrape {port = "metrics", allow = KEY_VALUE_STORE_METRICS_ALLOW, sample_limit = _KVS_SAMPLE_LIMIT}] if metrics else []
        logs = LogParse {
            format = "regex"
            regex = _VALKEY_LOG_RE
            timestamp = LogTimestamp {field = "ts", layout = "%d %b %Y %H:%M:%S.%L"}
            severity = LogSeverity {field = "lvl", mapping = _VALKEY_LEVEL}
            body = "msg"
        } if logs else Undefined
        checks = [HealthCheck {port = "valkey"}] if metrics else []
        dashboards = [_key_value_store_dashboard(_svc, name, _durable)] if metrics else []
        alerts = _kvs_alerts(name, _svc, _durable, env) if metrics and alerts else []
    }
}
