---
name: adopt/leaving
description: How to undo each piece forge adds to an existing repo — lint lanes, libraries and playbooks, telemetry (OTLP, forge obs tokens revoke), recorded deploys, forge.OnExternal hooks, Kubernetes YAML (forge env render), deploy history (forge ledger export), generated code (forge project disown), hosted secrets, and removing forge entirely. Say the exit before the user says yes.
emit: both
applies: any
---

# Leaving is easy too

Trust is part of the pitch. Before the user says yes to a piece (`adopt`),
tell them how to undo it. Say these, with the commands:

- **Lint lanes, libraries and playbooks** leave nothing behind but a CI step
  and ordinary imports (Apache-2.0).
- **Telemetry** is standard OTLP and the standard `OTEL_*` environment: point
  it elsewhere by changing `OTEL_EXPORTER_OTLP_ENDPOINT`. `forge obs tokens
  revoke` cuts an ingest token off within minutes.
- **Recorded deploys**: delete the `forge release record` step; their
  pipeline never depended on it. Revoking the CI token in the web app
  (Settings → API tokens) retires it.
- **External hooks**: `forge.OnExternal` runs their own tool; dropping the
  binding leaves that tool exactly as it was.
- **Kubernetes YAML**: `forge env render <env>` prints every object as plain
  YAML and contacts no cluster.
- **Deploy history**: `forge ledger where` names the backend, `forge ledger
  export` writes it as files, `forge release verify` proves each artifact still
  exists.
- **Code**: `forge project disown <file>` makes a generated file yours for good.
- **Secrets, the honest exception**: hosted secrets are write-only by design;
  the user keeps their own copy, or uses an external provider.
- **Removing forge**: delete `forge.yaml`, `deploy/kcl/` and `.forge/`; nothing
  in the app imports forge unless they chose its libraries or codegen.
