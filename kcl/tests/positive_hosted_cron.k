"""
Positive test — the HOSTED runtime admits kind='cron' (ADR 0002 §3).

Restricted runs services, workers, jobs and crons. A hosted cron is a
Kubernetes CronJob the control plane runs in the env's own namespace and
meters per second of each run, so it renders like any hosted workload:
published in output.workloads with its schedule and the fields that say how
its ticks fire, and with no Workload record in output.manifests (forge applies
nothing of its own for a hosted workload). What stays Full-only on a cron is
refused as it is on every kind (negative_runtime_mask_hosted_cron_sidecars.k).
"""

import forge
import forge.workloads as fw
import forge.tiers

# Deprecated public lookups remain accessible, but no longer refuse cron.
assert_legacy_cron_lookup = tiers.RESTRICTED_KIND_REASONS["cron"] == ""
assert_legacy_schedule_lookup = tiers.RESTRICTED_FIELD_REASONS["schedule"] == ""

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    workloads = [
        fw.Workload {
            name = "nightly"
            kind = "cron"
            image = _img
            args = ["sweep"]
            schedule = "@daily"
            runtime = forge.OnHosted {}
        }
        fw.Workload {
            name = "report"
            kind = "cron"
            image = _img
            args = ["report"]
            schedule = "30 6 * * 1"
            concurrencyPolicy = "Forbid"
            startingDeadlineSeconds = 300
            timeZone = "Europe/Berlin"
            activeDeadlineSeconds = 1800
            runtime = forge.OnHosted {}
        }
    ]
})

_w = {w.name: w for w in output.workloads}

assert_cron_published_hosted = _w["nightly"].runtime.type == "hosted" and _w["nightly"].kind == "cron"
assert_schedule_in_spec = _w["nightly"].spec.schedule == "@daily"
assert_tick_fields_in_spec = _w["report"].spec.concurrencyPolicy == "Forbid" and _w["report"].spec.startingDeadlineSeconds == 300 and _w["report"].spec.timeZone == "Europe/Berlin"
assert_deadline_in_spec = _w["report"].spec.activeDeadlineSeconds == 1800
assert_no_records = len([m for m in output.manifests if m.kind in ["Workload", "CronJob"]]) == 0
