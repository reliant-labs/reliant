# pr-review: an Engine design-partner backend

An advisory PR reviewer, built the way an Engine customer would build it: a small
backend that uses only `@reliantlabs/engine` to run the published workflow
[`pr-review.yaml`](./pr-review.yaml) for its own end users. It is Reliant's first
dogfood of Engine; the plan, and what it is meant to prove, is
`dev-docs/design/engine-dogfood.md`.

| File | What it does |
|---|---|
| `app.ts` | The logic, as fetch handlers: GitHub webhooks in, Engine calls out, Engine webhooks logged |
| `server.ts` | `node:http`: `POST /github`, `POST /engine`, `GET /healthz`; NDJSON logs on stdout |
| `setup.ts` | One-time cutover: publish the workflow, name the end users, register the webhook endpoint |
| `report.ts` | The two-week report: failure rate, latency and cost per node, per end user |

## How it maps to Engine

- **End user = repository**: `github:<owner>/<repo>`, display name `<owner>/<repo>`.
- **Runs**: a `pull_request` delivery (`opened`, `ready_for_review`, or `labeled`
  `agent:re-review`) on a non-draft PR of an allowlisted repo starts one run, keyed
  `pr-review:<owner>/<repo>#<n>@<head sha>`: GitHub redelivering it returns the same
  run. A re-review adds `:rereview:<delivery id>`. Run metadata: `repo`, `pr`, `sha`,
  `reason`, `source`. Only a sampled share of PRs is reviewed (`PR_REVIEW_SAMPLE_PERCENT`),
  decided per PR so all its events agree; the rest are logged `{"kind":"skipped"}`. The
  re-review label is never sampled out.
- **Approvals**: when the reviewer would request changes, the run comments on the PR
  and waits. A maintainer (comment `author_association` in `PR_REVIEW_DECIDERS`)
  replies `/engine approve` or `/engine deny` on the first line. The backend mints a
  60-second session token for the repository's end user (`runs:read`,
  `approvals:decide`) and decides with it. The app key never decides.
- **Webhooks**: Engine's deliveries are verified (Standard Webhooks) and logged as
  `{"kind":"engine_event",...}`; delivery is at least once, so readers dedupe on `webhookId`.
- **Report**: `runs.list` for status and latency, `usage.get` by end user for cost
  (the key needs `billing:read`). A run that completes with the workflow's `failure`
  outcome counts as a failure.

## Environment

| Variable | |
|---|---|
| `RELIANT_ENGINE_KEY` | The app key. Required. |
| `RELIANT_ENGINE_URL` | Engine's base URL; default the SDK's. |
| `GITHUB_WEBHOOK_SECRET` | The GitHub webhook's secret (content type `application/json`; events: pull requests, issue comments). Required by the server. |
| `RELIANT_WEBHOOK_SECRETS` | The Engine endpoint's `whsec_` secret, comma-separated (two during a rotation). `setup.ts` prints it. Until it is set the server runs, and `/engine` refuses every delivery with 503. |
| `PR_REVIEW_REPOS` | `owner/repo` allowlist, comma-separated. Required. |
| `PR_REVIEW_GITHUB_CONNECTION` | The organization's GitHub connection the workflow reads and posts with. For the dogfood it is the org's Reliant GitHub App installation, `controlplane:github-app:<installation id>`: reviews come from the App's bot (`reliant-labs[bot]`, the workflow's `github_login`). Required by the server. |
| `PR_REVIEW_WORKFLOW` | Default `pr-review`; `pr-review@prod` pins a label. |
| `PR_REVIEW_DECIDERS` | Default `OWNER,MEMBER`. |
| `PR_REVIEW_SAMPLE_PERCENT` | Share of PRs reviewed, 0 to 100, default 100. Per PR: SHA-256 of `<owner>/<repo>#<n>`, first 4 bytes, mod 100. |
| `PR_REVIEW_GUIDANCE` | Extra reviewer instructions. |
| `PR_REVIEW_PUBLIC_URL` | Where the server is reachable. Required by `setup.ts`. |
| `PORT` | Default 8080. |

`src/pr-review.test.ts` runs all of it against the in-process Engine (`src/test/fake-engine.ts`).

## Deploying

This directory is also a forge app, `engine-dogfood` (`forge.yaml`, `deploy/kcl/`): one env,
`prod`, on Reliant hosting. The `Dockerfile` builds `@reliantlabs/engine` from this checkout,
through the named build contexts `workloads.k` declares. The secrets are `forge.ManagedSecret`
references with no values. `PR_REVIEW_REPOS`, `PR_REVIEW_SAMPLE_PERCENT` and
`PR_REVIEW_GITHUB_CONNECTION` are literals in `deploy/kcl/prod/main.k`; the last is built from
`_github_installation`, the org's App installation id.

```bash
reliant forge env render prod          # what prod runs
reliant forge lint
docker buildx build --build-context engine=../.. --build-context sdkts=../../.. \
  --build-context web=../../../../../frontends/web -t pr-review .
```

Deploying is a cutover step that needs the owner's go-ahead (`dev-docs/design/engine-dogfood.md`
§9 and §11, which list the commands).
