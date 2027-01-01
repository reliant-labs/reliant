---
name: observability/release-health/services
description: Excuse one service from a release-health finding its figures do not measure, declared in the env's `forge.ReleaseHealth.services` (`forge.ReleaseHealthService {skip = ["latency"]}`): what is skipped, what stays judged, how the report says so (`not_evaluated`, the `skip` threshold), why a skip no longer holds `--early-pass`, and which codes may be skipped.
---

# Release health: one service's findings

A service whose figures are not what the finding measures can be excused from it, by name, in the env's own declaration. A Temporal worker's p95 is the length of its workflow activities, not of requests, so a release that runs longer activities warns `latency` on it every time, and a warn holds `--early-pass` to the end of the window:

```kcl
release_health = forge.ReleaseHealth {
    services = {"temporal-worker": forge.ReleaseHealthService {skip = ["latency"]}}
}
```

The key is the service name release health reports (a finding's `service`). A skipped finding is no finding: it neither fails, warns nor holds an early pass, and the report lists `latency not judged for temporal-worker: release_health.services declares it` under `not_evaluated` (a PASS never reads as covering it) and the declaration under `thresholds` (`skip`, `temporal-worker:latency`). Everything else is judged as before: that service's `error_rate`, every other service's latency, and every issue, alert and restart. Only the comparisons judged from a service's own figures can be skipped: `error_rate`, `latency`, the `browser_*`, `changed_op_*`, site-audit and `ai_*` findings; KCL refuses `new_issue`, `regressed_issue`, `alert_firing`, `workload_restarts` and the probe findings. It is the policy's, recorded with the release, never a `--threshold` override. A control plane that predates the field is sent the policy without it (bundle feature `shape-release-health-services`) and judges the service as before.
