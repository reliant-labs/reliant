---
name: adopt/estimating
description: Estimate adopting independent forge pieces after surveying an existing repo — agent and user time, scaling modifiers, a worked example and the approval phrasing template.
emit: both
applies: any
---

# Estimate adoption and present the plan

Survey the repo first (`adopt`), then use this rubric for only the pieces the
user chose.

## The estimate rubric

Minutes are **agent time**, then **user hands-on time**. Most of every step is
yours; the user mostly approves a diff or pastes a token. State both; never fold
yours into theirs.

| Step | Agent | User | Scaling |
|---|---|---|---|
| Linters: first findings | 5 | 1 | +5 to add the CI step; +5 if migrations need a `--scope` list (legacy `.down.sql` files) |
| Playbooks / MCP | 2 | 1 | none |
| Libraries | 15 | 2 | +10 per further service |
| Monitoring: instrument | 25 for the first service | 5 (set env vars where the app runs) | **+10 per further service in the same framework**, **+25 per further language or framework**, −10 if an OTel SDK is already there, −5 if a middleware layer exists, +10 with no structured logger |
| Monitoring: verify | 10 | 0–2 | +5 per service you must exercise |
| Monitoring: hosted (`forge obs init`) | 10 (init, then verify with `forge obs status`) | 10 (sign in; store the token as a secret; set the variables) | +10–30 per language with no OTel SDK; +10 per further service |
| Record deploys (`forge release record`) | 10 | 5 (mint the CI token, store it) | +5 per further pipeline or env |
| Parity (`forge.OnExternal` + `env verify`) | ~50 on top of Tier 1 | 5 | +15 per further workload; less when their tool has a dry run (`helm diff`) |
| Forge deploys (`adopt/deploy` Tier 1) | ~60 | 10 (sign in, approve the first plan, maybe a billing link) | +15 per further workload; +15 if the Dockerfile does not build on its own |
| Static site | 10 | 5 | +10 per further site (billing) |
| Migrations: keep their tool (`database.migrations`) | 10 | 2 | +10–20 to declare the migrate job when forge deploys |
| Ownership knobs | 10 | 2 | none |
| Several repositories | 60 for the first repo | 10 | +15 per further repo |
| Previews / gates / env base | 30 / 15 / 10 | 5 | +10 for the CI recipe that creates and deletes previews |
| Secrets | 10 + 2 per secret | 1 per secret (the user pastes values) | +10 with an external store |
| Codegen | a few hours per service | 20 review | scope it with the user first |

Rules: sum only the steps the user chose; round to 5 minutes; give a range when
two modifiers are uncertain. Never
say "free" beyond static sites in the person's one free hosting organization:
a static site elsewhere, or a hosted workload or database, needs Reliant Cloud
billing (the deploy queues, exits 7 and prints the link). If the survey breaks
an assumption (no Dockerfile, migrations outside `db/migrations`, a polyrepo),
say so and revise the number out loud. **When the honest estimate is long, say
so.** "Easy" is a claim the numbers must back.

**Worked example.** Two Express services, one already on `pino`; GitHub
Actions deploys with Helm; Postgres with goose files under `db/migrations`
named `*.up.sql`; the user wants monitoring, and linters too.

- Linters: 5 + 5 (CI step) = **~10 min**
- Monitoring: 25 + 10 (second service) − 5 (Express middleware) = **~30 min**,
  verify **~15 min**
- Hosted dashboards on top: `forge obs init prod` and a check **~10 min**, and the
  variables go in the same Helm values; then `forge release record` after the
  Helm job **~10 min**, so each deploy gets a verdict.
- Total **~75 min of agent time; ~15 min of yours** (sign in, set the
  variables and one CI secret in the Helm values and the repo; read the diffs).

## The phrasing template

Present the plan before changing anything, then wait for a yes.

```
I looked at the repo: [N services, language/framework, CI, deploy method,
migration tool, existing observability].

Adding [piece] here is easy — about [T] min of my time and [U] min of yours
(you mostly [approve a diff / set an env var / paste a token]):

  1. [step] (~[m] min) — [what you can see afterwards]
  2. [step] (~[m] min) — [...]

It is additive: [one small PR / these N files]; nothing in your layout moves,
and you can stop after any step. To undo it: [the exit for this piece].

Shall I start with step 1?
```

Never write "easy" without the numbers, or the numbers without the undo line.
After each step, verify (each sub-skill says how), report what you saw, and only
then offer the next piece.
