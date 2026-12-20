---
name: observability/alerts/static-sites
description: The built-in alerts a static site gets — only the uptime defaults (UptimeCheckFailing, UptimeCheckDown, CertificateExpiring), why it gets no others, when they can fire, and how to opt out per env.
---

# Static sites: the uptime defaults

A static site has no services, so `forge generate` writes no `alert-defaults_gen.json` for it, and it gets none of the service, frontend, metadata or platform defaults. **It does get the two uptime defaults** (`UptimeCheckFailing` / `UptimeCheckDown`, `CertificateExpiring` / `CertificateExpiringSoon`), because they read only the env's own uptime checks. A hosted site gets a check at its root with no declaration, so a hosted env with `observability` declared records these four rules. They use the same SQL, ids and routes (in-app, then Slack) as in any other project.

They cannot fire on missing data. `UptimeCheckFailing` / `UptimeCheckDown` need at least one probe result for the check in the last 15 minutes. `CertificateExpiring*` needs a certificate the prober saw. So an env whose prober is not running yet, or has not reached it, records the rules and they stay quiet.

To opt out per env, disable them like any other default:

```python
observability = forge.Observability {
    alerts = forge.Alerts {defaults = {
        "uptime-check-failing": forge.AlertDefault {enabled = False}
        "certificate-expiring": forge.AlertDefault {enabled = False}
    }}
}
```

Alternatively, `uptime = forge.Uptime {defaults = False}` removes the derived checks themselves, and with no checks there are no uptime alerts (`observability/uptime`).
