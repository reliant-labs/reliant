---
name: deploy/hosting/sidecars
description: Sidecars on Reliant hosting — the shared pod security contract, image and environment restrictions, resource accounting, native sidecars for jobs and cron, and the claimable-plan restriction.
---

# Hosted sidecars

**Sidecars** run hosted (a database proxy, a log shipper, an agent). The hosted
pod contract is per pod, so a sidecar gets what the main container gets: the
VM boundary, the namespace's egress policy, image admission (an image outside
the trusted registries, or another org's, is refused) and `imagePullPolicy:
Always`, the hardened read-only, non-root `securityContext`, and the OTLP and
LLM environment. Its fields are judged like the main container's, so the env
channels hosting refuses (`secretRef`, `configMapRef`, `fieldRef`) are refused
inside a sidecar too, and its image must name a registry and be pinned (a
release pins it by digest). Its ports are container ports only: nothing routes
to them, and the main container reaches them on `127.0.0.1`.

- Its resources count. The size band (4 GiB per vCPU) judges the POD's total
  request, the main container plus every sidecar, and quota and the meter bill
  that total. The refusal's fix is the main container's block that puts the
  pod back on the band.
- A `job` or `cron` sidecar must be `native = True`: a Job's pod finishes only
  when every container exits, and a plain sidecar never does. A native one
  starts first and is stopped after the main container exits.
- The anonymous (claimable) plan runs one container: sign up to add sidecars.
- A control plane on an older forge refuses `sidecars` at deploy, naming the
  field; it is admitted once the platform runs a forge that allows it.
