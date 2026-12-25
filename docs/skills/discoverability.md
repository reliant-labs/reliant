# Skill discoverability: does `forge skill search` find the feature?

An agent that cannot find a forge feature by the words it knows reaches for an
outside tool: asked about "speed insights", one went to Lighthouse while forge
already measured real-user Core Web Vitals. This page is the inventory of
user-facing forge features, the phrases a user or agent types for each, and
where `forge skill search <phrase>` lands. The test
`internal/cli/skill_search_discoverability_test.go` pins every row: a phrase
that stops landing on its skill fails CI.

## How search scores

Per query word (lower-cased, stop words such as "a", "my", "how" dropped):

| Where the word appears | Score |
|---|---|
| the skill's path, name, or `keywords:` frontmatter | 3 |
| its description | +1 |
| its body | +1 |
| the whole query is one of its `keywords:` phrases | +3 once |

Highest score first, then path. One-time migration notes
(`relevance: migration`, everything under `migrations/`) rank after every live
skill unless the query names a version (`v1.12.0`), says "upgrade", or names a
segment of the note's path (`tests-capture`). Scores are unchanged by that; only
the order is.

`keywords:` is a YAML list in a skill's frontmatter: the phrases a reader types
for the skill that its path and description do not say — a synonym
("flaky"), a question ("who uses my app"), or the third-party product it
replaces ("Codecov", "Sentry", "LaunchDarkly"). `forge skill list --json` and
`forge skill search --json` carry it as `keywords`, so a harness with its own
search (reliant reads `skill list --json --with-bodies`) can score it too.
`pkg/skills.Skill` does not carry it: a slice field would make that struct
non-comparable, an incompatible change at major 1. `forge skill
load` (and every harness rendering through it) prints a skill without its
`keywords:`: they are index input, and a reader's context and the skill's
delivery budget go to the body. A frontmatter that is not valid YAML (an
unquoted `: ` in a description) still yields its keywords through the
line-by-line fallback parser.

## Adding a feature or a skill

1. Add a row to `skillSearchInventory` in
   `internal/cli/skill_search_discoverability_test.go`: the feature, the skill
   that should answer it, and 3–6 phrases a user would type, including the
   third-party product agents would otherwise reach for.
2. Run `task test:short -- ./internal/cli/ -run TestSkillSearchInventory`.
3. A miss is fixed in the skill: its path, description or `keywords:`. A skill
   for a feature agents would otherwise take outside forge opens with one line
   saying so ("use this, not Codecov").
4. If a new skill is the better answer for an existing phrase, move the phrase.

## Inventory, before and after

Before: forge `024eb4ea0` (main when this was measured). After: this change.
✅ is the expected skill first; otherwise the skill that came first.
Before **55/180**, after **180/180**.

| Phrase | Expected first | Before | After |
|---|---|---|---|
| speed insights | `observability/site-speed` | ✅ | ✅ |
| page speed | `observability/site-speed` | ✅ | ✅ |
| core web vitals | `observability/site-speed` | ✅ | ✅ |
| lighthouse | `observability/site-speed` | ✅ | ✅ |
| slow page loads | `observability/site-speed` | `ci/gate/uploads` | ✅ |
| seo | `deploy/static-site/seo` | ✅ | ✅ |
| google ranking | `deploy/static-site/seo` | `adopt/mobile-app` | ✅ |
| search engine optimization | `deploy/static-site/seo` | `research-methodology` | ✅ |
| sitemap | `deploy/static-site/seo` | ✅ | ✅ |
| open graph tags | `deploy/static-site/seo` | `migrations/v1.0.0/composition-graph` | ✅ |
| site audit | `deploy/static-site/seo` | `observability/site-speed` | ✅ |
| accessibility | `deploy/static-site/seo` | `code-review/ux-review-methodology` | ✅ |
| a11y | `deploy/static-site/seo` | ✅ | ✅ |
| wcag | `deploy/static-site/seo` | `ux-design` | ✅ |
| screen reader | `deploy/static-site/seo` | `adopt/linters` | ✅ |
| alt text | `deploy/static-site/seo` | `deploy/build-contexts` | ✅ |
| product analytics | `observability/product-analytics` | ✅ | ✅ |
| who uses my app | `observability/product-analytics` | `adopt/mobile-app` | ✅ |
| page views | `observability/product-analytics` | `auth/public-pages` | ✅ |
| funnel | `observability/product-analytics` | `observability/dashboards/panels` | ✅ |
| retention | `observability/product-analytics` | `deploy/lifecycle` | ✅ |
| google analytics | `observability/product-analytics` | ✅ | ✅ |
| active users | `observability/product-analytics` | `auth/import-users` | ✅ |
| conversion rate | `observability/product-analytics` | `gtm/choose-strategies` | ✅ |
| track custom events | `observability/product-events` | ✅ | ✅ |
| track a button click | `observability/product-events` | ✅ | ✅ |
| session replay | `frontend-runtime/telemetry/replay` | ✅ | ✅ |
| user sessions | `observability/sessions` | ✅ | ✅ |
| what did the user do | `observability/sessions` | `adopt` | ✅ |
| fullstory | `observability/sessions` | — (no hit) | ✅ |
| error tracking | `observability/query/issues` | `migrations/v1.0.0/connect-errors` | ✅ |
| sentry | `observability/query/issues` | `observability/destination/exports` | ✅ |
| exceptions in production | `observability/query/issues` | `api/role-interface` | ✅ |
| crash reports | `observability/query/issues` | `adopt/mobile-app` | ✅ |
| grouped errors | `observability/query/issues` | `migrations/v1.0.0/connect-errors` | ✅ |
| logs | `observability/query` | `debug/frontend-logs` | ✅ |
| search logs | `observability/query` | `research-methodology` | ✅ |
| tail logs | `observability/query` | `debug/frontend-logs` | ✅ |
| production logs | `observability/query` | `debug/frontend-logs` | ✅ |
| traces | `observability/query` | `forge` | ✅ |
| distributed tracing | `observability/query` | `observability/tracing-lint` | ✅ |
| slow endpoints | `observability/query` | ✅ | ✅ |
| apm | `observability/query` | `binaries/selfupdate` | ✅ |
| custom metrics | `observability/metrics` | ✅ | ✅ |
| prometheus metrics | `observability/metrics` | ✅ | ✅ |
| profiling | `observability/profiles` | `ml/discover` | ✅ |
| cpu profile | `observability/profiles` | `migrations/v1.8.0/profile-guided-builds` | ✅ |
| flame graph | `observability/profiles` | `architecture/graph-checks` | ✅ |
| memory leak | `observability/profiles` | `code-review/performance-review` | ✅ |
| pprof | `observability/profiles` | `debug/telemetry` | ✅ |
| alerts | `observability/alerts` | ✅ | ✅ |
| alerting | `observability/alerts` | `db/store` | ✅ |
| pagerduty | `observability/alerts` | ✅ | ✅ |
| slack alerts | `observability/alerts` | ✅ | ✅ |
| notify me when errors spike | `observability/alerts` | `observability/instrument/react-native` | ✅ |
| uptime | `observability/uptime` | ✅ | ✅ |
| uptime monitoring | `observability/uptime` | `observability/monitoring-only` | ✅ |
| is my site down | `observability/uptime` | `deploy/static-site` | ✅ |
| pingdom | `observability/uptime` | — (no hit) | ✅ |
| certificate expiry | `observability/uptime` | ✅ | ✅ |
| status page | `observability/status-page` | ✅ | ✅ |
| statuspage | `observability/status-page` | ✅ | ✅ |
| cron monitoring | `observability/heartbeats` | `deploy/hosting/cron` | ✅ |
| heartbeat | `observability/heartbeats` | ✅ | ✅ |
| dead man's switch | `observability/heartbeats` | `ci/slots` | ✅ |
| missed scheduled job | `observability/heartbeats` | `adopt/data-ml-jobs` | ✅ |
| dashboards | `observability/dashboards` | `db/dashboards` | ✅ |
| grafana | `observability/dashboards` | `observability/destination/exports` | ✅ |
| dora metrics | `observability/dora` | `observability/metrics` | ✅ |
| deployment frequency | `observability/dora` | ✅ | ✅ |
| change failure rate | `observability/dora` | | ✅ |
| lead time | `observability/dora` | | ✅ |
| time to restore | `observability/dora` | | ✅ |
| mttr | `observability/dora` | | ✅ |
| did my deploy work | `observability/check` | `deploy/hosting/workflow-secrets` | ✅ |
| release health | `observability/release-health` | ✅ | ✅ |
| verify a deploy | `observability/check` | `deploy/external` | ✅ |
| canary analysis | `observability/check` | `code-review/architecture-review` | ✅ |
| audit log | `observability/audit-log` | ✅ | ✅ |
| audit trail | `observability/audit-log` | ✅ | ✅ |
| who changed what | `observability/audit-log` | `deploy/plan` | ✅ |
| llm observability | `observability/ai` | `observability/llm-migration` | ✅ |
| token usage | `observability/ai` | `deploy/managed-identity/upstream-tokens` | ✅ |
| ai evals | `observability/ai/evals` | ✅ | ✅ |
| bot traffic | `observability/edge` | `adopt/strangler` | ✅ |
| ai crawlers | `observability/edge` | `adopt/rails-django-node` | ✅ |
| datadog | `observability/destination` | `observability/destination/exports` | ✅ |
| export telemetry | `observability/destination` | `observability/destination/exports` | ✅ |
| weekly digest | `observability/digest` | ✅ | ✅ |
| feature flags | `observability/changes` | `adopt/linters` | ✅ |
| feature flag | `observability/changes` | ✅ | ✅ |
| a/b test | `observability/changes` | `ci/test-report` | ✅ |
| ab testing | `observability/changes` | `frontend-testing` | ✅ |
| experiments | `observability/changes` | ✅ | ✅ |
| launchdarkly | `observability/changes` | — (no hit) | ✅ |
| gradual rollout | `observability/changes` | `ci/lint-rollout` | ✅ |
| remote config | `observability/changes` | `binaries/config-files` | ✅ |
| test results | `ci/test-report` | ✅ | ✅ |
| test analytics | `ci/test-report` | `observability/product-analytics` | ✅ |
| test history | `ci/test-report` | ✅ | ✅ |
| slowest tests | `ci/test-report` | `migrations/v1.12.0/tests-capture` | ✅ |
| code coverage | `testing/code-coverage` | `code-review` | ✅ |
| coverage | `testing/code-coverage` | `ci/extending` | ✅ |
| diff coverage | `testing/code-coverage` | `ml/discover` | ✅ |
| codecov | `testing/code-coverage` | `ci/extending` | ✅ |
| untested code | `testing/code-coverage` | `code-review` | ✅ |
| coverage report | `testing/code-coverage` | `ci/test-report` | ✅ |
| flaky tests | `testing/flakes` | `migrations/v1.12.0/tests-capture` | ✅ |
| flaky | `testing/flakes` | `ci/gate/quarantine` | ✅ |
| quarantine a test | `ci/gate/quarantine` | ✅ | ✅ |
| intermittent test failures | `testing/flakes` | `ci/test-report` | ✅ |
| test flakes | `testing/flakes` | `ci/test-report` | ✅ |
| retry failed tests | `ci/retry-failed` | ✅ | ✅ |
| vulnerabilities | `vuln` | `migrations/v1.11.0/sbom-vulnerabilities` | ✅ |
| dependency vulnerabilities | `vuln` | `migrations/v1.11.0/sbom-vulnerabilities` | ✅ |
| cve | `vuln` | `ci/gate` | ✅ |
| snyk | `vuln` | `ci/extending` | ✅ |
| sbom | `vuln` | `migrations/v1.11.0/sbom-vulnerabilities` | ✅ |
| vulnerable packages | `vuln` | `migrations/v1.19.0/internal-packages` | ✅ |
| security scan | `vuln/security-scan` | ✅ | ✅ |
| secret scanning | `vuln/security-scan` | `deploy/control-plane-secret` | ✅ |
| leaked secrets | `vuln/security-scan` | `deploy/external-secrets` | ✅ |
| gitleaks | `vuln/security-scan` | ✅ | ✅ |
| supply chain security | `vuln/security-scan` | ✅ | ✅ |
| secrets | `secrets` | `deploy/external-secrets` | ✅ |
| secret management | `secrets` | `deploy/control-plane-secret` | ✅ |
| store a password | `secrets` | `deploy/key-value-store` | ✅ |
| vault | `secrets` | `adopt` | ✅ |
| .env file | `secrets` | `binaries/config-files` | ✅ |
| backups | `db/backups` | `deploy/hosting/sleep` | ✅ |
| database backup | `db/backups` | `vuln/database` | ✅ |
| restore database | `db/backups` | `vuln/database` | ✅ |
| point in time recovery | `db/backups` | `deploy/training` | ✅ |
| pitr | `db/backups` | `frontend-workspaces` | ✅ |
| rate limit | `api/rate-limit` | `db/generated-orm` | ✅ |
| rate limiting | `api/rate-limit` | `db/generated-orm` | ✅ |
| throttling | `api/rate-limit` | `observability/resources` | ✅ |
| too many requests | `api/rate-limit` | `ci/toolchain` | ✅ |
| email | `deploy/email` | `auth/authorization` | ✅ |
| send email | `deploy/email` | `auth/authorization` | ✅ |
| transactional email | `deploy/email` | `activity` | ✅ |
| smtp | `deploy/email` | `deploy/managed-identity` | ✅ |
| sendgrid | `deploy/email` | `contracts` | ✅ |
| pricing | `compare` | `gtm/choose-strategies` | ✅ |
| hosting cost | `compare` | `deploy/hosting` | ✅ |
| how much does it cost | `compare` | `observability/ai` | ✅ |
| vercel alternative | `compare` | ✅ | ✅ |
| billing | `deploy/hosted-capacity` | `adopt/estimates` | ✅ |
| deploy queued on billing | `deploy/hosted-capacity` | `db/deploy-migrations` | ✅ |
| custom domain | `deploy/domains` | ✅ | ✅ |
| dns | `deploy/domains` | `debug/multi-cluster-e2e` | ✅ |
| https certificate | `deploy/domains` | `deploy/openbao-public` | ✅ |
| preview environments | `deploy/preview` | ✅ | ✅ |
| pr previews | `deploy/preview` | ✅ | ✅ |
| preview deployments | `deploy/preview` | ✅ | ✅ |
| rollback | `deploy/release` | `deploy/rollback-floor` | ✅ |
| roll back a deploy | `deploy/release` | `deploy/rollback-floor` | ✅ |
| query production database | `db/query` | ✅ | ✅ |
| read prod data | `db/query` | `observability/product-analytics` | ✅ |
| seed data | `db/seeding` | ✅ | ✅ |
| fake data | `db/seeding` | `vuln/database` | ✅ |
| migration locks | `db/analyze` | `db/deploy-migrations` | ✅ |
| zero downtime migration | `db/analyze` | `db/deploy-migrations` | ✅ |
| file upload | `storage/blobstore` | `migrations/v1.12.0/ci-oidc-uploads` | ✅ |
| s3 | `storage/blobstore` | ✅ | ✅ |
| object storage | `storage/blobstore` | `observability/destination/inventory-objects` | ✅ |
| redis | `deploy/key-value-store` | ✅ | ✅ |
| cache | `deploy/key-value-store` | `testing/cache` | ✅ |
| job queue | `deploy/key-value-store` | `adopt/data-ml-jobs` | ✅ |
| cron | `deploy/hosting/cron` | ✅ | ✅ |
| scheduled job | `deploy/hosting/cron` | `adopt/data-ml-jobs` | ✅ |
| managed postgres | `deploy/hosting` | `deploy/managed-identity` | ✅ |
| database hosting | `deploy/hosting` | ✅ | ✅ |
| authentication | `auth` | ✅ | ✅ |
| login | `auth` | ✅ | ✅ |
| passkeys | `auth/frontend` | `auth/account` | ✅ |
| magic link | `auth/frontend` | `deploy/managed-identity` | ✅ |
| api keys | `auth/api-keys` | ✅ | ✅ |
| call an llm | `llm` | `deploy/llm` | ✅ |
| openai | `llm` | `deploy/llm` | ✅ |
| debugger | `debug` | ✅ | ✅ |
| breakpoint | `debug` | `code-review/ux-review-methodology` | ✅ |
| license compliance | `ci/license` | ✅ | ✅ |
| github actions | `ci` | `service-layer/transactions` | ✅ |

## The obs read verbs: dora, experiments, uptime, vitals

`forge obs dora`, `forge obs experiments` and `forge obs uptime` gave DORA
metrics, experiment results and uptime results a CLI path, and each skill that
documents one carries its readers' phrases as keywords. Before: the three verbs
merged, without those keywords (the DORA phrases were then keywords of
`observability/dashboards`). After: this change. Before **13/19**, after
**19/19**.

| Phrase | Expected first | Before | After |
|---|---|---|---|
| dora | `observability/dora` | ✅ | ✅ |
| lead time for changes | `observability/dora` | `observability/dashboards` | ✅ |
| change failure rate | `observability/dora` | `observability/dashboards` | ✅ |
| time to restore | `observability/dora` | `db/backups` | ✅ |
| mttr | `observability/dora` | ✅ | ✅ |
| obs dora | `observability/dora` | ✅ | ✅ |
| experiment results | `observability/changes` | ✅ | ✅ |
| a/b test results | `observability/changes` | ✅ | ✅ |
| is my experiment significant | `observability/changes` | ✅ | ✅ |
| experiment readout | `observability/changes` | ✅ | ✅ |
| obs experiments | `observability/changes` | ✅ | ✅ |
| uptime results | `observability/uptime` | ✅ | ✅ |
| availability | `observability/uptime` | `ci/gate/affected` | ✅ |
| downtime | `observability/uptime` | `db/analyze` | ✅ |
| outages | `observability/uptime` | `auth/sessions` | ✅ |
| is my site up | `observability/uptime` | ✅ | ✅ |
| obs uptime | `observability/uptime` | ✅ | ✅ |
| web vitals | `observability/site-speed` | ✅ | ✅ |
| obs vitals | `observability/site-speed` | ✅ | ✅ |

## Production readiness review

`readiness` reviews an app its owner wants checked, whether or not it uses
forge. These phrases are pinned with the skill; there was no skill for them
before, so there is no earlier result to compare with.

| Phrase | Expected first |
|---|---|
| production readiness | `readiness` |
| production ready | `readiness` |
| readiness review | `readiness` |
| report card | `readiness` |
| scorecard | `readiness` |
| launch checklist | `readiness` |
| ready to launch | `readiness` |

## Phrases held out of the tuning

These paraphrases were written after the keywords and measured once, without
tuning on them, to check the change generalizes beyond the pinned phrases. They
are not pinned. Before **4/36**, after **30/36**.

| Phrase | Expected first | Before | After |
|---|---|---|---|
| which tests are flaky | `testing/flakes` | `migrations/v1.12.0/tests-capture` | ✅ |
| flaky test detection | `testing/flakes` | `ci/test-report` | ✅ |
| how much of my code is covered by tests | `testing/code-coverage` | `ml/discover` | `code-review/code-hygiene-review` |
| coverage of the changed lines | `testing/code-coverage` | `migrations/v1.8.0/profile-guided-builds` | ✅ |
| codecov alternative | `testing/code-coverage` | `gtm/positioning` | ✅ |
| scan dependencies for vulnerabilities | `vuln` | `vuln/security-scan` | ✅ |
| known cves in my images | `vuln` | `binaries/config-files` | `deploy/delivery-policy` |
| scan the repo for leaked secrets | `vuln/security-scan` | ✅ | ✅ |
| track errors in production | `observability/query/issues` | `db/versioning` | ✅ |
| sentry alternative | `observability/query/issues` | `gtm/positioning` | ✅ |
| roll out a feature to 10% of users | `observability/changes` | `ci/lint-rollout` | ✅ |
| feature flag service | `observability/changes` | `migration-service` | ✅ |
| run an a/b test | `observability/changes` | ✅ | ✅ |
| how many people use my app | `observability/product-analytics` | `adopt/mobile-app` | `adopt/mobile-app` |
| signup funnel | `observability/product-analytics` | `observability/dashboards/panels` | ✅ |
| google analytics alternative | `observability/product-analytics` | ✅ | ✅ |
| read the logs of prod | `observability/query` | `observability/product-events/any-source` | `db/query` |
| find slow traces | `observability/query` | `observability/llm-migration` | ✅ |
| why is my service using so much cpu | `observability/profiles` | `debug/isolate` | `compare` |
| monitor if the site is up | `observability/uptime` | `ml/discover` | ✅ |
| alert me on slack when errors spike | `observability/alerts` | `frontend-runtime/telemetry` | ✅ |
| how do I back up my database | `db/backups` | `adopt/rails-django-node` | ✅ |
| restore the database to yesterday | `db/backups` | `vuln/database` | ✅ |
| add rate limiting to my api | `api/rate-limit` | `api/connect-v2` | ✅ |
| limit requests per user | `api/rate-limit` | `code-review/performance-review` | ✅ |
| send a welcome email | `deploy/email` | `auth/authorization` | ✅ |
| email provider | `deploy/email` | `auth/external-provider` | ✅ |
| improve my google ranking | `deploy/static-site/seo` | `deploy/managed-identity` | ✅ |
| check accessibility of my site | `deploy/static-site/seo` | `observability/check` | ✅ |
| audit my site for seo | `deploy/static-site/seo` | ✅ | ✅ |
| where do I put api keys | `secrets` | `auth/api-keys` | `auth/api-keys` |
| manage secrets per environment | `secrets` | `deploy/managed-identity` | ✅ |
| how much will hosting cost | `compare` | `deploy/hosting` | ✅ |
| monitor a cron job | `observability/heartbeats` | `adopt/data-ml-jobs` | ✅ |
| what did this user do before the error | `observability/sessions` | `adopt` | ✅ |
| roll back to the previous release | `deploy/release` | `deploy/rollback-floor` | ✅ |

## Features forge does not have

Search cannot route to what is not there. These came up in the inventory and
have no forge feature; a skill would only send the reader somewhere else:

- **Load testing** (k6, Locust): no forge verb or library.
- **Penetration testing**: none. `forge security scan` (`vuln/security-scan`)
  covers SBOMs, vulnerabilities, committed secrets and licenses, and the
  Reliant PR security reviewer threat-models each diff; neither is a pentest.

## Features with no CLI path to their data

forge records the data for these, but an agent has no structured verb to read
it (the gap `forge obs vitals`, `obs dora`, `obs experiments` and `obs uptime`
closed for site speed, DORA metrics, experiment results and uptime results):

| Feature | Where the data is | What an agent can do today |
|---|---|---|
| Hosting spend and usage | the billing pages | `forge env shape` prints requests, not spend or usage |
| Email sending domains and delivery (`forge.Email` on Reliant Cloud) | control plane | none; hosted app mail is refused at deploy until the control plane delivers it |
