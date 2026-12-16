"""
Positive test — a forge.KeyValueStore is watched by default
(kcl/key_value_store_telemetry.k), through the ordinary Telemetry contract.

Pins:
  1. A hosted durable store with no telemetry renders one `keyvaluestore`
     target: its pod (`app.kubernetes.io/name`), placed by the platform (no
     cluster or namespace), the bounded :9121 exporter scrape, the Valkey
     log parse, a tcp check on 6379 and a dashboard, marked as forge's.
  2. With the env's observability on, it carries the durable alerts, each
     scoped to the env and named for the store; a cache carries only the
     two that apply to it (a cache evicts by design).
  3. With observability unset, it carries no alerts (an env without
     observability evaluates none, and render refuses declared ones).
  4. `telemetry` replaces the default; `default_telemetry = False` renders
     nothing.
  5. A store on the dev compose Valkey or forge.KeyValueStoreExternal
     renders no target: forge runs no exporter for it.
  6. The default leaves out a signal the env's observability does not ship.
  7. The allow list keeps exactly the exporter's names the dashboard and
     the alerts read.
"""

import forge
import regex

_obs = forge.Observability {local_port = 4318}

_t = lambda stores: [forge.KeyValueStore], obs: any -> {str:} {
    _out = forge.render(forge.Bundle {
        project = "shop"
        env = "prod"
        control_plane = forge.ControlPlane {}
        key_value_stores = stores
        observability = obs
    })
    {t.service_name: t for t in _out.telemetry} if _out.telemetry else {}
}

# The env's declared alerts: shape.alerts' source, the rules render records.
_alerts = lambda stores: [forge.KeyValueStore], obs: any -> {str:} {
    _out = forge.render(forge.Bundle {
        project = "shop"
        env = "prod"
        control_plane = forge.ControlPlane {}
        key_value_stores = stores
        observability = obs
    })
    {r.alert: r for r in _out.observability.alerts.rules} if _out.observability and _out.observability.alerts else {}
}

# 1: the default on Reliant Cloud.
_h = _t([forge.KeyValueStore {name = "job-queue", runtime = forge.OnHosted {}}], Undefined)
_q = _h["job-queue-valkey"]
assert_placement = len(_h) == 1 and _q.attachment == "keyvaluestore" and _q.source == "keyvaluestore:job-queue" \
    and _q.runtime == "hosted" and _q.cluster == "" and _q.namespaces == [] \
    and _q.selector == {"app.kubernetes.io/name": "job-queue"} and _q.container == "valkey"
assert_ports = _q.ports == {"metrics": 9121, "valkey": 6379}
assert_scrape = len(_q.metrics) == 1 and _q.metrics[0].port_name == "metrics" \
    and _q.metrics[0].allow == forge.KEY_VALUE_STORE_METRICS_ALLOW and _q.metrics[0].sample_limit == 1000
assert_logs = _q.logs.format == "regex" and _q.logs.body == "msg" and _q.logs.severity.field == "lvl" \
    and _q.logs.severity.mapping.warn == ["#"] and _q.logs.timestamp.layout == "%d %b %Y %H:%M:%S.%L"
assert_check = _q.checks[0].port_name == "valkey" and _q.checks[0].kind == "tcp"
assert_dashboard = _q.dashboards[0].id == "job-queue-valkey" and len(_q.dashboards[0].panels) > 0
assert_no_policy = "network_policy" not in _q
assert_origin = _q.origin == "default" and _q.default_alerts

# The Valkey log line the regex parses (a forked child's notice).
assert_log_line = regex.match("12:C 30 Nov 2026 10:00:00.123 * DB saved on disk", forge.key_value_store_telemetry("q").logs.regex)
assert_no_log_garbage = not regex.match("random text", forge.key_value_store_telemetry("q").logs.regex)

# 2: the default alerts, scoped to the env and named for the store.
_durable = _alerts([forge.KeyValueStore {name = "job-queue", runtime = forge.OnHosted {}}], _obs)
_durable_want = ["Job_queueValkeyDown", "Job_queueValkeyMemoryNearMax", "Job_queueValkeyPersistenceFailing", "Job_queueValkeyRejectingConnections", "Job_queueValkeyWritesRefused"]
assert_durable_alerts = sorted([a for a in _durable if a.startswith("Job_queueValkey")]) == _durable_want
assert_memory_critical = _durable["Job_queueValkeyMemoryNearMax"].labels.severity == "critical" \
    and "redis_memory_max_bytes" in _durable["Job_queueValkeyMemoryNearMax"].expr \
    and "used / maxmemory > 0.9" in _durable["Job_queueValkeyMemoryNearMax"].expr
assert_env_scoped = all a in _durable { not a.startswith("Job_queueValkey") or "deployment.environment.name'] = 'prod'" in _durable[a].expr } \
    and all a in _durable { not a.startswith("Job_queueValkey") or "ServiceName = 'job-queue-valkey'" in _durable[a].expr }
assert_oom = "Attributes['err'] = 'OOM'" in _durable["Job_queueValkeyWritesRefused"].expr \
    and _durable["Job_queueValkeyWritesRefused"].labels.severity == "critical"
assert_persistence = "redis_aof_last_bgrewrite_status" in _durable["Job_queueValkeyPersistenceFailing"].expr \
    and "redis_rdb_last_bgsave_status" in _durable["Job_queueValkeyPersistenceFailing"].expr
assert_service_label = _durable["Job_queueValkeyDown"].labels.service == "job-queue-valkey"
_cache = _alerts([forge.KeyValueStore {name = "sessions", mode = "cache", runtime = forge.OnHosted {}}], _obs)
assert_cache_alerts = sorted([a for a in _cache if a.startswith("SessionsValkey")]) == ["SessionsValkeyDown", "SessionsValkeyRejectingConnections"]

# 3: no observability, no alerts (and the env still renders).
assert_no_obs_no_alerts = _q.metrics and forge.key_value_store_telemetry("job-queue", "durable", "prod", True, True, False).alerts == []

# 4: replace, and off.
_mine = forge.Telemetry {checks = [forge.HealthCheck {port = "valkey"}]}
_r = _t([forge.KeyValueStore {name = "queue", runtime = forge.OnHosted {}, telemetry = _mine}], Undefined)
assert_replaced = _r["queue-valkey"].metrics == [] and len(_r["queue-valkey"].checks) == 1 and "origin" not in _r["queue-valkey"]
assert_off = _t([forge.KeyValueStore {name = "queue", runtime = forge.OnHosted {}, default_telemetry = False}], Undefined) == {}

# 5: nothing for a store forge runs no exporter for.
_ext = forge.render(forge.Bundle {
    project = "shop"
    env = "prod"
    key_value_stores = [forge.KeyValueStore {name = "queue", runtime = forge.KeyValueStoreExternal {url = forge.ManagedSecret {name = "REDIS_URL"}}}]
})
assert_external_none = not _ext.telemetry
_dev_queue = forge.KeyValueStore {name = "queue", runtime = forge.KeyValueStoreOnCompose {port = 16379}}
_dev = forge.render(forge.Bundle {
    project = "shop"
    lifecycle = "local"
    key_value_stores = [_dev_queue]
    workloads = [forge.valkey_workload(_dev_queue)]
})
assert_compose_none = not _dev.telemetry

# 6: the default follows the env's signals.
_nometrics = _t([forge.KeyValueStore {name = "queue", runtime = forge.OnHosted {}}], forge.Observability {
    local_port = 4318
    signals = forge.ObservabilitySignals {metrics = False}
})
assert_no_metrics_default = _nometrics["queue-valkey"].metrics == [] and _nometrics["queue-valkey"].checks == [] \
    and _nometrics["queue-valkey"].dashboards == [] and _nometrics["queue-valkey"].logs.body == "msg"
_nologs = _t([forge.KeyValueStore {name = "queue", runtime = forge.OnHosted {}}], forge.Observability {
    local_port = 4318
    signals = forge.ObservabilitySignals {logs = False}
})
assert_no_logs_default = not _nologs["queue-valkey"].logs and len(_nologs["queue-valkey"].metrics) == 1
_none = forge.Observability {
    local_port = 4318
    signals = forge.ObservabilitySignals {metrics = False, logs = False}
}
assert_no_signals_no_default = _t([forge.KeyValueStore {name = "queue", runtime = forge.OnHosted {}}], _none) == {}
# Explicit checks are independent of metrics/log collection and must survive.
_explicit = _t([forge.KeyValueStore {name = "queue", runtime = forge.OnHosted {}, telemetry = _mine}], _none)
assert_no_signals_keeps_explicit = len(_explicit["queue-valkey"].checks) == 1 and "origin" not in _explicit["queue-valkey"]

# Distinct valid names with the same CamelCase spelling must render together.
_collisions = _alerts([
    forge.KeyValueStore {name = "foo-bar", runtime = forge.OnHosted {}}
    forge.KeyValueStore {name = "foo--bar", runtime = forge.OnHosted {}}
], _obs)
assert_distinct_alert_names = len([a for a in _collisions if a.startswith("Foo_barValkey")]) == 5 \
    and len([a for a in _collisions if a.startswith("Foo__barValkey")]) == 5

# 7: every series the dashboard and the alerts read is one the scrape keeps.
_read = [
    "redis_up", "redis_connected_clients", "redis_blocked_clients", "redis_rejected_connections_total", "redis_memory_used_bytes",
    "redis_memory_max_bytes", "redis_evicted_keys_total", "redis_errors_total", "redis_mem_fragmentation_ratio", "redis_commands_processed_total",
    "redis_keyspace_hits_total", "redis_keyspace_misses_total", "redis_db_keys", "redis_expired_keys_total", "redis_aof_last_write_status",
    "redis_aof_last_bgrewrite_status", "redis_rdb_last_bgsave_status", "redis_rdb_changes_since_last_save",
]
assert_allow_covers_reads = all m in _read { regex.match(m, "^(" + forge.KEY_VALUE_STORE_METRICS_ALLOW + ")$") }
assert_allow_bounded = not regex.match("redis_exporter_build_info", "^(" + forge.KEY_VALUE_STORE_METRICS_ALLOW + ")$") \
    and not regex.match("redis_key_size", "^(" + forge.KEY_VALUE_STORE_METRICS_ALLOW + ")$")
