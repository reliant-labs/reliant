---
name: readiness/checks/shipping
description: Readiness checks for releases, compatibility and data. Release approval, signing and attestation, SBOMs, undoing a bad release, rollback floors, release health after deploy, API and migration compatibility, deprecation, backups, point-in-time recovery, tested restores, audit trails, export and deletion, each with why it matters, how to check it and the usual fix.
emit: both
applies: any
---

# Readiness checks: releases, compatibility, data

`readiness/checks` has the results, the CI commands and the traps that apply to
every area. Read it first.

## Releases

| Check | Why it matters | How to check | Usual fix |
|---|---|---|---|
| **Releases are automated** | Manual steps get forgotten under pressure | Follow the last release from merge to live. Which steps did a person do? | Put the steps in one CI job |
| **Tests must pass before release (key)** | Untested code can reach users | Does the release job wait for the tests on the same commit? | Make the release depend on a passing test run |
| **A failed step stops the release (key)** | A half-finished release breaks things quietly | Read the log of a **successful** release and look for steps that failed | Remove the settings that ignore errors |
| **A second person approves a release** | Releases are the riskiest change there is | Look for an approval step in CI or the host. Who approved the last few? | Turn on the approval step in the CI tool |
| **A version leads back to its exact code** | You can't fix what you can't identify | Take the version running now and find its commit | Tag each release, and put the commit in the build |
| **Signed, with provenance (attestation)** | Users can check who built it, and from what code | Look for a signing step, then check a published file or image | Use the signing your registry or CI offers |
| **SBOM for each release** | You can tell at once if a new vulnerability affects you | Look for a list of components stored with each release | Generate one in the release job with Syft or a CycloneDX tool |
| **A bad release can be undone** | It decides how long an outage lasts | Look for written steps, and ask when they were last used | Keep earlier builds, write the steps and practise them |
| **The oldest safe version is known (rollback floor)** | Going back past a database change can lose data | Is it written down which versions can't run on today's database? | Note it with each migration that breaks old code |
| **Release health is judged after deploy** | Users shouldn't be the first to notice | After a deploy, does something compare errors and speed with before? | Check error rate and speed for 30 minutes, then record the result |

```bash
gh release list --json tagName,publishedAt,isPrerelease --limit 20
git tag --sort=-creatordate | head -20
git rev-parse <commit>^{tree}                        # the same tree means the same files
gh attestation verify <file> --repo <owner>/<repo>   # provenance made by GitHub
gh attestation verify oci://<image> --repo <owner>/<repo>   # the same, for an image
# container images: the identity is the CI workflow that signed it
cosign verify-attestation --type slsaprovenance1 --certificate-identity-regexp '<workflow URL>' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com <image>@<digest>
npm audit signatures                                 # npm packages you've installed
```

PyPI and npm can publish provenance from CI at no cost. For PyPI, look at the
file's page on the site.

**With forge.** These need an app that forge deploys:

- `forge env deploy prod <version>` undoes a release by deploying an earlier
  one, and records it. Nothing rolls back by itself, by design.
- `forge env floor show prod` lists the rollback floors, and a deploy below one
  is refused.
- The image workflow forge generates for GitHub signs container images and adds
  provenance. Don't claim an SLSA level from it. forge writes the SBOM when it
  cuts a release, not in that workflow.

If their own CI deploys the app, `forge obs check` can still judge a release.
It needs a Reliant account and the app's telemetry. A `forge release record`
step after their deploy job tells it when the release went out (`deploy/record`).

**Good:** a release is one tested build with a known commit, and undoing it
takes minutes and has been practised.

**Trap:** before you call a release untested, look for other runs: a branch may
have tested the same files. Signing says who built something, not that it's safe. An
app nobody downloads has less need for signing and an SBOM. Say so under "why it
matters", and score what you saw.

**When a second approver does not apply:** on a team of one, or when every merge
ships by itself, because the review check already covers it. On a larger team, it
still applies to anything released separately, such as a command-line tool or a
library.

**More than one way to release:** a product may ship a website on every merge and
a command-line tool by hand. Score each check on the weakest path users depend
on, and name the path. `readiness/checks` says what counts as a separate app.

## Compatibility

| Check | Why it matters | How to check | Usual fix |
|---|---|---|---|
| **Old saved data and clients keep working (key)** | An upgrade shouldn't break people who did nothing | Look for tests that load old files, old records or old client requests | Save samples from each release and test against them |
| **Public API changes are checked for breaks (key)** | A library's users find out when their build fails | For a library, SDK or command-line tool: is the public API compared with the last release? | Add a comparison tool from the table below. For a command-line tool, test its commands and output against the last release |
| **Web API changes are checked for breaks (key)** | Old mobile apps and integrations keep calling it | For HTTP, GraphQL or RPC: is the schema compared on each change? Ordinary tests count under Testing. Without a saved schema or a comparison with the last release, this is a Gap | Add a comparison tool from the table below |
| **Database migrations are checked before they run (key)** | One bad migration can lock or lose data | Look for a migration linter in CI, or a trial run on a copy | Add a linter from the table below |
| **Features are deprecated before they're removed** | Users need time to move | Score what was removed in the last year. Was there a warning first, and for how long? Warnings on features that are still there don't count | Warn for at least one release, and name the replacement |
| **The changelog matches what shipped** | People upgrade on what it says | Compare the last release's notes with the commits in it | Build it from merged changes, then edit by hand |

| What changes | Free tools that compare it |
|---|---|
| Python library | griffe |
| TypeScript library | API Extractor |
| Go library | gorelease, apidiff |
| Java, Kotlin library | japicmp, Revapi |
| Rust library | cargo-semver-checks |
| .NET library | the SDK's package validation |
| HTTP API with an OpenAPI file | oasdiff |
| GraphQL | GraphQL Inspector |
| Protobuf, gRPC | `buf breaking`. It covers protobuf APIs only |
| Postgres migrations | Squawk |
| Rails, Django migrations | strong_migrations, django-migration-linter |

Two forge commands check migrations with no forge project. Both expect
`*.up.sql` files in `db/migrations`. The second takes another folder with
`--dir`. It runs the SQL with full database rights, which can include running
commands on this machine, so ask first and use it only on SQL you trust:

```bash
forge lint --migration-safety   # drops, NOT NULL with no default, unsafe index builds
forge db analyze --base <older commit>   # runs the migrations added since then on a throwaway Postgres
```

- **Either can pass having checked nothing:** the lint when the files are
  somewhere else, and `forge db analyze` when no migration is new. Without
  `--base`, new means not yet on the default branch. Read the output, not just
  the exit code.
- The lint reports every down migration as an error, and new files without a
  timestamp version. Those are forge's own rules, not problems in this app.

**Good:** old and new code can both run during a migration, and a breaking
change can't merge by accident.

**Trap:** read every later migration before you report one, as a later file
often fixes it. Before a first stable version, breaking changes may be
deliberate.

**Which API check:** a **public API** is a library, SDK or command-line tool. A
**web API** is a set of HTTP, GraphQL or RPC endpoints. Score each API once. Most
hosted apps have only a web API, so the public API check **does not apply**. For
most libraries it's the other way round.

## Data

Most of this lives outside the repo, so ask before you score it.

| Check | Why it matters | How to check | Usual fix |
|---|---|---|---|
| **Backups are on (key)** | Without one, a mistake is permanent | Look at the database's settings, or ask for the time of the latest backup | Turn them on at the database host |
| **Point-in-time recovery** | A daily backup can lose a day of work | Is it on, and how far back does it go? | Turn it on at the database host, if the plan has it |
| **A restore has been tested (key)** | A backup nobody has restored may not work | Ask when, how long it took, and who checked the data | Restore to a new database, time it, and write it down |
| **Audit trail of who changed what** | You can answer "who did this?" after an incident | Look for a record of admin actions and changes to customer data | Record who, what and when for sensitive actions |
| **Customer data can be exported and deleted** | Customers ask, and the law may require it | Follow the code, including files, logs and other services | Write one tested job for each |

**Where to look:** infrastructure code (Terraform, Pulumi, Helm), the database
host's console, and scheduled jobs. For the audit trail, look for tables or
models named audit, event or history, or a library: PaperTrail (Ruby),
django-auditlog (Python), Hibernate Envers (Java).

**With forge.** Postgres hosted on Reliant Cloud comes with backups and
point-in-time recovery, except on a free unclaimed deploy.
`forge db backups prod` shows how far back it goes. A restore creates a new
database beside the old one.

**Good:** backups run by themselves, someone restored one in the last 3
months, and the time it took is written down.

**Trap:** managed databases often have backups the repo doesn't show. A copy on
the same server isn't a backup, and neither is a replica: it repeats the
mistake. Deleting a customer isn't finished while their files, logs or search
records remain.
