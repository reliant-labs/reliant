---
name: cloud/what-you-get
description: Tell your user what they just got from Reliant and what the next step adds — the adoption ladder (0 Observe, 1 Record & secure, 2 Gate & drive, 3 Host, 4 Grow beside, 5 Native) with each rung's evidence-checked benefits and status, which rung a command you just ran put them on, and `forge why --cloud --at <rung>` to quote. Load it after a deploy, `forge obs init`, `forge release record` or `project new --kind any/observe/app`, or when a user asks "what do I get?".
applies: any
---

# What your user got, and what the next rung adds

After a step that changes what Reliant does for an app, tell the user two
things, in this order: what they have now, and the one next step that adds the
most. Quote the registry rather than paraphrase it: every line below, and every
line `forge why --cloud` prints, is a benefit whose evidence a test resolves
against this binary.

## The ladder

<!-- @benefits tiers -->

_(hosted)_ needs Reliant Cloud; _(Reliant)_ needs the Reliant agent harness.
Every rung is additive and each one can be the last. `adopt/any-stack` walks
the same rungs, with the playbook for each app shape.

## Which rung the user is on

Name the highest rung whose step has happened. Skipping is normal: a static
site deployed to Reliant Cloud is on rung 3 without rungs 1 and 2.

| What just happened | Rung |
|---|---|
| `forge obs init <env>`, and the app sends `OTEL_*` telemetry | 0 Observe |
| `forge release record` runs after the CI deploy step, or `forge security scan` ran | 1 Record & secure |
| `forge env deploy <env>` drove a workload bound to `forge.OnExternal` hooks or a `forge.platforms` preset | 2 Gate & drive |
| `forge env deploy <env>` to an env bound to Reliant Cloud (`forge.OnHosted`), or `--claimable` | 3 Host |
| `forge project new --kind service --beside <dir>`: new forge services next to the legacy app | 4 Grow beside |
| the app is a forge project throughout (scaffolded by `forge project new`, or ported) | 5 Native |

A project forge scaffolded from the start is on rung 5, and on rung 3 too once
an env is hosted: the ladder is the path in for an app that began elsewhere.

## What to say

```bash
forge why --cloud --at 3          # what rungs 0–3 give, then rung 4 in full
forge why --cloud --at host --json  # forge.why.cloud/v1, to quote from
```

1. **What they have.** The rung's benefits (`get`), by title, with the one
   claim that matters most to this user. Say which need Reliant Cloud.
2. **The next rung.** Its `do` and `start` command, and the one or two
   benefits that answer what the user has asked for. Say that it is optional.
3. Nothing else: not the whole ladder, unless they ask.

Never offer a benefit from `coming` (or a rung whose status is not shipped) as
available. If a line here disagrees with `forge why --cloud`, the binary wins;
report the skill (`forge report-bug`).

## For something that renders the ladder

Deploy output, a console or a web page reads `forge why --cloud --json`
(the MCP `why` tool with `cloud: true`), never a copy of the table:

```json
{
  "schema": "forge.why.cloud/v1",
  "tiers": [
    {
      "rung": 3, "id": "host", "title": "Host",
      "status": "shipped",
      "do": "Bind the env to Reliant Cloud: …",
      "start": "forge project new --in-place --kind app --dry-run",
      "skill": "forge skill load deploy/hosting",
      "get": [{"id": "managed-postgres", "title": "Managed Postgres", "claim": "…",
               "category": "host", "status": "enforced", "availability": "hosted"}],
      "coming": []
    }
  ],
  "at": 3,
  "next": {"rung": 4, "id": "grow-beside", "…": "…"},
  "docs": "docs/hosted/capability-tiers.md",
  "more": "forge project benefits --all"
}
```

`status` is `shipped`, `partial` or `coming`, computed from the cited
benefits; `at` and `next` appear only with `--at` (`next` is absent at the
top). Rungs are numbered from 0 and `tiers[i].rung == i`. Go code in forge
reads the same data from `internal/benefits` (`Registry.Tiers`,
`Registry.TierStatus`, `Registry.TierBenefits`, `Registry.Tier`,
`Registry.NextTier`). The page is `docs/hosted/capability-tiers.md`, rendered
from the same registry.
