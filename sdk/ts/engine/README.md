# @reliantlabs/engine

Reliant Engine's TypeScript SDK: publish [Reliant](https://github.com/reliant-labs/reliant)
workflows and run them for your own end users. It runs in Node 18+, edge runtimes
(Cloudflare Workers, Vercel Edge, Deno, Bun) and the browser. Licensed Apache-2.0.

```ts
import { Engine, isRunEvent } from "@reliantlabs/engine";

const engine = new Engine({ apiKey: process.env.RELIANT_ENGINE_KEY });

const run = await engine.runs.start({
  workflow: "triage",
  endUser: "cust_8812",
  inputs: { ticket: "Refund for order #4411?" },
  idempotencyKey: "ticket-4411",
});

for await (const event of engine.runs.events(run.id)) {
  if (isRunEvent(event, "run.completed")) console.log(event.payload.outcome);
}
```

The quickstart is [docs/sdk/engine.mdx](../../../docs/sdk/engine.mdx). Its snippets
are the files in `examples/quickstart/`, which `src/quickstart.test.ts` runs
against an in-process Engine server (`src/test/fake-engine.ts`, the real Connect
protocol over fetch). The test also fails when the page stops quoting the files
verbatim.

| | |
|---|---|
| `Engine` | One client per credential: `apiKey` (your backend's app key) or `sessionToken` (an end-user token, for a browser). Using an app key in a browser prints a loud warning. |
| `engine.runs` | `start`, `get`, `list`/`listAll`, `cancel`, and `events(runId, { afterSeq })`: an async iterable that reconnects and resumes after the last seq it yielded, treats 45s of silence as a dead connection, and ends with the run. |
| `engine.workflows` | `publish` (one YAML document or a bundle), `validate`, `get`, `list`, `deprecate`, `promote`. |
| `engine.endUsers` | `upsert`, `get`, `list`, `delete`, `createSessionToken`. |
| `engine.webhookEndpoints` | `create` (returns the secret once), `update`, `rotateSecret`, `listDeliveries`, `redeliver`, ... |
| `engine.approvals` | `listPending`/`listAllPending` (the app key, or a session token for its own end user), and `decide` and `answer`, which take an end-user session token (`approvals:decide`, `questions:answer`): the app key is always refused (`end_user_session_required`). Both are idempotent: a repeat returns `replayed: true`. |
| `engine.usage` | `get` and `export` (needs reliant#4133). |
| `verifyWebhook` | Standard Webhooks v1 (HMAC-SHA256), timestamp tolerance, several secrets during a rotation. Returns the same `RunEvent` the stream yields. `signWebhook` builds a delivery for your handler's tests. |
| `EngineError` | Every failure: the Connect `code` and the server's stable `reason`. `RateLimitedError` (`retryAfterMs`), `IdempotencyKeyReusedError` (`originalRunId`), `EngineNotEnabledError`, `EndUserSessionRequiredError`, `NotPendingError`. |

Retries are automatic only for calls that are safe to repeat: those with an
idempotency key, and those the proto declares `NO_SIDE_EFFECTS` or `IDEMPOTENT`
(every read, `endUsers.upsert`/`delete`, `approvals.decide`/`answer`).
They retry on `rate_limited` (after `Retry-After`), `idempotency_key_in_flight`,
`unavailable`, `aborted` and dropped connections.

## Building and testing

The package is a member of the `frontends/web` pnpm workspace: `pnpm install` in
`frontends/web` installs its dependencies. Then, here:

```bash
npx vitest run            # its tests (frontends/web's web lane runs them too)
npx tsc -p tsconfig.json  # typecheck, the examples included
node scripts/build.mjs    # dist/, as published
```

`src/gen` is generated: `reliant forge generate` (the `sdk-engine-ts-gen` hook,
`buf.gen.sdk-engine-ts.yaml`) replaces it from `proto/reliant/engine/v1`.

The package is `private` and has never been published: publishing it needs the
owner's sign-off and the `@reliantlabs/engine` name reserved on npm.
