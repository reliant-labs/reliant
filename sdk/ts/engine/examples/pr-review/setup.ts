// One-time cutover, run by the key's owner:
//
//     RELIANT_ENGINE_KEY=... PR_REVIEW_REPOS=reliant-labs/forge,reliant-labs/reliant \
//       PR_REVIEW_PUBLIC_URL=https://pr-review.example npx tsx examples/pr-review/setup.ts
//
// It publishes pr-review.yaml, names one end user per allowlisted repository,
// and registers this server's /engine route as a webhook endpoint. Safe to run
// again: an unchanged workflow is not republished, and an endpoint already at
// the URL is kept (its secret is not shown again; rotate it to get a new one).

import { readFile } from "node:fs/promises";
import { pathToFileURL } from "node:url";
import { Engine, type RunEventType, type WorkflowVersion } from "@reliantlabs/engine";
import { configFromEnv, endUserFor, type PrReviewConfig } from "./config.js";

/** The run events the report is built from. */
export const ENGINE_EVENT_TYPES: RunEventType[] = [
  "run.started",
  "run.completed",
  "run.failed",
  "run.canceled",
  "approval.requested",
  "approval.decided",
];

export interface SetupOptions {
  /** pr-review.yaml's text. */
  workflowYaml: string;
  /** Where this server is reachable; the endpoint is `<publicUrl>/engine`. */
  publicUrl: string;
  /** Labels to point at the published version ("prod"). */
  promote?: string[];
}

export interface SetupResult {
  version: WorkflowVersion;
  /** False when the same workflow was published already. */
  published: boolean;
  /** The end users, `github:<owner>/<repo>`. */
  endUsers: string[];
  endpointId: string;
  endpointUrl: string;
  /** The new endpoint's signing secret; undefined when the endpoint existed. */
  secret: string | undefined;
}

export async function setup(
  engine: Engine,
  config: Pick<PrReviewConfig, "repos">,
  opts: SetupOptions,
): Promise<SetupResult> {
  const { version, created } = await engine.workflows.publish({ workflow: opts.workflowYaml, promote: opts.promote });

  const endUsers: string[] = [];
  for (const repo of config.repos) {
    const { endUser } = await engine.endUsers.upsert(endUserFor(repo), {
      displayName: repo,
      metadata: { source: "github", repo },
    });
    endUsers.push(endUser.externalId);
  }

  const url = `${opts.publicUrl.replace(/\/+$/, "")}/engine`;
  const existing = (await engine.webhookEndpoints.list()).find((e) => e.url === url);
  if (existing) {
    return { version, published: created, endUsers, endpointId: existing.id, endpointUrl: url, secret: undefined };
  }
  const { endpoint, secret } = await engine.webhookEndpoints.create({
    url,
    description: "pr-review: run events for the two-week report",
    eventTypes: ENGINE_EVENT_TYPES,
  });
  return { version, published: created, endUsers, endpointId: endpoint.id, endpointUrl: url, secret };
}

// Run as a script (not when a test imports setup).
if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const config = configFromEnv(process.env, "setup");
  const engine = new Engine({ apiKey: config.engineKey, baseUrl: config.engineUrl });
  const r = await setup(engine, config, {
    workflowYaml: await readFile(new URL("./pr-review.yaml", import.meta.url), "utf8"),
    publicUrl: config.publicUrl!,
  });
  console.log(`${r.published ? "published" : "unchanged"} ${r.version.name}@v${r.version.version}`);
  console.log(`end users: ${r.endUsers.join(", ")}`);
  console.log(`webhook endpoint ${r.endpointId} -> ${r.endpointUrl}`);
  // The secret is shown only now: store it where server.ts reads it.
  if (r.secret) console.log(`set RELIANT_WEBHOOK_SECRETS=${r.secret}`);
  else console.log("the endpoint existed: RELIANT_WEBHOOK_SECRETS is unchanged");
}
