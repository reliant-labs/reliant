// Copyright (c) 2026 Reliant Labs

/**
 * Overlays for a connection pinned to hosts and who may use it (Settings →
 * Integrations → a connection's Access, Requests and Activity tabs, and the
 * Integrations nav item's count). Acme's Attio key, sent only to
 * api.attio.com, is in GRANTS mode:
 *
 *   connection-access          two workflow versions granted (Acme's CRM sync,
 *                              shop's weekly pipeline report), members' agent
 *                              chats off; two requests waiting (maya's lead
 *                              enrichment, which approves and has a step whose
 *                              host is not on the list, and priya's project
 *                              copy of the CRM sync, which changed since and
 *                              is refused as stale); 32 uses over two pages
 *   connection-access-empty    the same connection, nothing granted, asked or used
 *   connection-access-member   Alex as a member of Acme, not an admin: the
 *                              use log answers with Alex's own rows only
 *
 * Its writes (grant, revoke, the agent-chat switch, decide) are answered in
 * memory, so a harness can walk the flows; each overlay starts fresh when it
 * is built. A grant or an approval names the digest the admin reviewed: one
 * that names none is refused (`connection_grant_review_required`), a grant
 * whose digest is not the workflow's current one is refused
 * (`connection_grant_digest_changed`), and an approval whose digest is not the
 * request's (`connection_grant_reviewed_digest_mismatch`).
 *
 * Maya's "Enrich new leads" runs a project workflow (attio-upsert) whose
 * upsert step takes its connection from an input (`may_name`), and chooses a
 * preset at run time, so its preview carries two definitions and the presets
 * it covers. Previewed as an account workflow with no project, it has no
 * digest (`unfrozen_catalog`), as the server answers. The Inbox lists the two
 * pending requests to an admin (not to a member), and the stripe-webhooks
 * chat carries the card for maya's request. `connectionAccessWorld`
 * hands a test `edit` to change a workflow in the middle of a review. Hosts and
 * methods only, as the real log: no path or query.
 */
import { Code, ConnectError } from "@connectrpc/connect";
import type { MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import { OrganizationService } from "@/gen/controlplane/services/organization/v1/organization_pb";
import {
  ConnectionAccessMode,
  ConnectionAuthKind,
  ConnectionGrantRequestStatus,
  ConnectionOwnerKind,
  ConnectionService,
  ConnectionStatus,
  WorkflowSource,
  type ListConnectionEventsRequest,
  type ListConnectionsResponse,
  type WorkflowPrincipalSchema,
} from "@/gen/reliant/v1/connection_pb";
import { SharingService } from "@/gen/reliant/v1/sharing_pb";
import { ApprovalService, ApprovalStatus, ApprovalType, ConnectionGrantCardStatus, type ListApprovalsByChatResponse } from "@/gen/reliant/v1/approval_pb";
import { InboxCategory, InboxItemKind, InboxService, type ListInboxResponse } from "@/gen/reliant/v1/inbox_pb";
import { WorkflowDraftStatus, WorkflowService } from "@/gen/reliant/v1/workflow_pb";

import { defineFixturePack, type FixturePack } from "../../transport";
import { connectionHandlers } from "../handlers/reliant/connections";
import { chatHandlers } from "../handlers/reliant/chats";
import { inboxHandlers } from "../handlers/reliant/inbox";
import { serve } from "../handlers/serve";
import { DAY, DEMO_ORG, demoNow, HOUR, MINUTE } from "../shopStory";
import { APP_USER, CHAT_IDS, isoAgo, PROJECT_IDS } from "../workspace";

/** The chat whose run maya's request came from: it carries the request's card. */
export const GRANT_CARD_CHAT = CHAT_IDS.stripeWebhooks;

export const ATTIO_CONNECTION_ID = "shop-conn-attio";
const ATTIO_HOST = "api.attio.com";

/** The connection-access overlays' variants. */
export type ConnectionAccessVariant = "full" | "empty" | "member";

/** A reason the server stamps (x-forge-error-reason), as hooks/connection-access-queries.ts reads it. */
const STALE_REASON = "connection_grant_request_stale";
const DIGEST_CHANGED_REASON = "connection_grant_digest_changed";
const REVIEW_REQUIRED_REASON = "connection_grant_review_required";
const MISMATCH_REASON = "connection_grant_reviewed_digest_mismatch";

const hex = (seed: string) => seed.padEnd(64, "0").slice(0, 64);
const DIGESTS = {
  crmSync: `wfc1:${hex("3f9a1c7e52d4b08a6c1e9f3b7d25a04c8e61b97f0a3d52c6e8b14f07a9d36c2")}`,
  weeklyReport: `wfc1:${hex("b81d07f3a9c62e5b4d18f07a3c95e26b1d74f08a2c63e91b5d07f4a8c2e6b93")}`,
  leadEnrich: `wfc1:${hex("9c4e2b6a17f05d38c9e2a41b6f07d93c5a28e14b7f60d29c3a85e71b4d06f2")}`,
  crmProject: `wfc1:${hex("e07a55c3b19d24f68a0e73c5b92d16f04a8e37c1b56d92f07e3a48c6b15d9e")}`,
} as const;

type Principal = MessageInitShape<typeof WorkflowPrincipalSchema>;
type Version = { source: WorkflowSource; workflowId?: string; projectId?: string; path?: string; name: string; digest: string; yaml: string };

const CRM_SYNC_YAML = `name: crm-sync
title: CRM sync to Attio
description: Copy each new paying customer into Attio as a company and a person.

inputs:
  crm_connection:
    type: string
    default: ''

triggers:
  - schedule:
      cron: "0 * * * *"

entry: [new_customers]

nodes:
  - id: new_customers
    type: action
    uses: http/request@1
    with:
      url: https://api.shop.example/v1/customers?since={{ inputs.since }}
      method: GET

  - id: upsert_company
    type: action
    uses: http/request@1
    with:
      connection: "{{ inputs.crm_connection }}"
      url: https://api.attio.com/v2/objects/companies/records
      method: PUT
      json:
        data:
          values:
            domains: ["{{ item.domain }}"]

  - id: upsert_person
    type: action
    uses: http/request@1
    with:
      connection: "{{ inputs.crm_connection }}"
      url: https://api.attio.com/v2/objects/people/records
      method: PUT
`;

const WEEKLY_REPORT_YAML = `name: weekly-pipeline-report
title: Weekly pipeline report
description: Summarize the week's deals from Attio and post them to #sales.

entry: [deals]

nodes:
  - id: deals
    type: action
    uses: http/request@1
    with:
      connection: attio
      url: https://api.attio.com/v2/objects/deals/records/query
      method: POST

  - id: summarize
    type: call_llm
    args:
      prompt: Summarize these deals for the sales channel.
      context: "{{ nodes.deals.data.json }}"

  - id: post
    type: action
    uses: slack/post_message@1
    with:
      channel: "#sales"
      text: "{{ nodes.summarize.output }}"
`;

const LEAD_ENRICH_YAML = `name: enrich-new-leads
title: Enrich new leads
description: Look up each new signup's company and add what Attio knows to the lead.

entry: [signups]

nodes:
  - id: signups
    type: action
    uses: http/request@1
    with:
      url: https://api.shop.example/v1/signups?status=new
      method: GET

  - id: find_company
    type: action
    uses: http/request@1
    with:
      connection: attio
      url: https://api.attio.com/v2/objects/companies/records/query
      method: POST
      json:
        filter:
          domains: "{{ item.email_domain }}"

  - id: research
    type: call_llm
    args:
      prompt: Look the company up in Attio and write two lines on why this lead matters.
      tools: [http__request]
      connections:
        http: attio

  - id: log_note
    type: action
    uses: http/request@1
    with:
      connection: attio
      url: https://app.attio.com/api/v1/notes
      method: POST

  - id: upsert
    type: workflow
    ref: project://attio-upsert
    presets:
      default: "{{ inputs.upsert_preset }}"
    args:
      crm_connection: attio

  - id: notify
    type: action
    uses: slack/post_message@1
    with:
      channel: "#leads"
      text: "{{ nodes.research.output }}"
`;

/** The project workflow Enrich new leads runs: its upsert step takes its connection from an input. */
const ATTIO_UPSERT_YAML = `name: attio-upsert
title: Upsert a company in Attio
description: Create or update the company record, then add it to the leads list.

inputs:
  crm_connection:
    type: string
    default: ''

entry: [upsert_company]

nodes:
  - id: upsert_company
    type: action
    uses: http/request@1
    with:
      connection: "{{ inputs.crm_connection }}"
      url: https://api.attio.com/v2/objects/companies/records
      method: PUT

  - id: add_to_list
    type: action
    uses: http/request@1
    with:
      connection: attio
      url: https://api.attio.com/v2/lists/leads/entries
      method: POST
`;

/** The definitions each version runs (beyond itself), as the server lists them: project workflows by path. */
const CHILDREN: Readonly<Record<string, { workflowRef: string; source: string; path: string; yaml: string }[]>> = {
  "shop-wfd-lead-enrich": [{ workflowRef: "project://attio-upsert", source: "project", path: ".reliant/workflows/attio-upsert.yaml", yaml: ATTIO_UPSERT_YAML }],
};

/** The project presets a version covers, when it chooses one at run time. */
const PRESETS: Readonly<Record<string, { name: string; contentHash: string; yaml: string }[]>> = {
  "shop-wfd-lead-enrich": [
    {
      name: "upsert-careful",
      contentHash: `sha256:${hex("5a1e09c7d2b4f6a8")}`,
      yaml: "name: upsert-careful\ntags: [attio-upsert]\nparams:\n  dry_run: true\n  batch_size: 10\n",
    },
    { name: "upsert-fast", contentHash: `sha256:${hex("e4c2a08b19d7f3c5")}`, yaml: "name: upsert-fast\ntags: [attio-upsert]\nparams:\n  batch_size: 200\n" },
  ],
};

const CRM_PROJECT_YAML = CRM_SYNC_YAML.replace("title: CRM sync to Attio", "title: CRM sync (project copy)").replace(
  "description: Copy each new paying customer into Attio as a company and a person.",
  "description: The repository's copy of the CRM sync, with a deals step.",
);

const VERSIONS: Version[] = [
  { source: WorkflowSource.ACCOUNT, workflowId: "shop-wfd-crm-sync", name: "CRM sync to Attio", digest: DIGESTS.crmSync, yaml: CRM_SYNC_YAML },
  {
    source: WorkflowSource.PROJECT,
    projectId: PROJECT_IDS.shop,
    path: ".reliant/workflows/weekly-pipeline-report.yaml",
    name: "Weekly pipeline report",
    digest: DIGESTS.weeklyReport,
    yaml: WEEKLY_REPORT_YAML,
  },
  { source: WorkflowSource.ACCOUNT, workflowId: "shop-wfd-lead-enrich", name: "Enrich new leads", digest: DIGESTS.leadEnrich, yaml: LEAD_ENRICH_YAML },
  {
    source: WorkflowSource.PROJECT,
    projectId: PROJECT_IDS.shop,
    path: ".reliant/workflows/crm-sync.yaml",
    name: "CRM sync (project copy)",
    digest: DIGESTS.crmProject,
    yaml: CRM_PROJECT_YAML,
  },
];

const principalOf = (v: Version): Principal => ({
  source: v.source,
  workflowId: v.workflowId ?? "",
  projectId: v.projectId ?? "",
  path: v.path ?? "",
  definitionDigest: v.digest,
  displayName: v.name,
});

const [CRM_SYNC, WEEKLY_REPORT, LEAD_ENRICH, CRM_PROJECT] = VERSIONS;

function versionOf(w: Principal | undefined): Version | undefined {
  if (!w) return undefined;
  return VERSIONS.find((v) =>
    w.source === WorkflowSource.ACCOUNT ? v.workflowId === w.workflowId : v.projectId === w.projectId && v.path === w.path,
  );
}

/** A version's own ref, as a sub-workflow's references name its definition. */
const rootRefOf = (v: Version) => (v.source === WorkflowSource.PROJECT ? `project://${/^name: (\S+)/m.exec(v.yaml)?.[1] ?? ""}` : (/^name: (\S+)/m.exec(v.yaml)?.[1] ?? ""));

/**
 * The steps of `yaml` that name the connection, each at its `- id:` line in
 * that definition, with the hosts its URLs name. A step whose connection is
 * an expression may name it at run time (`mayName`), as the server reports.
 */
function referencesOf(yaml: string, workflowRef: string) {
  const lines = yaml.split("\n");
  const out: { workflowRef: string; nodeId: string; nodeKind: string; urlHosts: string[]; line: number; mayName: boolean }[] = [];
  lines.forEach((line, i) => {
    const id = /^ {2}- id: (\S+)/.exec(line)?.[1];
    if (!id) return;
    const block: string[] = [];
    for (let j = i + 1; j < lines.length && !/^ {2}- id: /.test(lines[j]); j++) block.push(lines[j]);
    const text = block.join("\n");
    const llm = /type: call_llm/.test(text);
    // An action names its connection (`connection:`); an LLM step binds one for its http__request tool (`connections: {http: …}`).
    if (llm ? !/connections:\s*\n\s+http:/.test(text) : !/connection:/.test(text)) return;
    const kind = llm ? "call_llm" : /type: workflow/.test(text) ? "workflow" : (/uses: (\S+)/.exec(text)?.[1] ?? "action");
    // The model picks an LLM step's URLs at run time: it names no host, as the server reports it.
    const hosts = llm ? [] : [...new Set([...text.matchAll(/https:\/\/([a-z0-9.-]+)/g)].map((m) => m[1]))];
    const mayName = /connection: "\{\{/.test(text);
    out.push({ workflowRef, nodeId: id, nodeKind: kind, urlHosts: hosts, line: i + 1, mayName });
  });
  return out;
}

const attio = () => ({
  id: ATTIO_CONNECTION_ID, integrationId: "http", authKind: ConnectionAuthKind.API_KEY, name: "Attio", accountLabel: "",
  externalAccountId: "", scopes: [], status: ConnectionStatus.ACTIVE, statusReason: "", isDefault: false,
  accessExpiresAt: "", lastUsedAt: isoAgo(12 * MINUTE), createdAt: isoAgo(9 * DAY), updatedAt: isoAgo(9 * DAY), params: {},
  senderId: "", ownerKind: ConnectionOwnerKind.ORG, orgId: DEMO_ORG,
  allowedHosts: [ATTIO_HOST], accessMode: ConnectionAccessMode.GRANTS,
});

type Grant = { id: string; principal: { case: "workflow"; value: Principal } | { case: "attendedAgent"; value: Record<string, never> }; grantedBy: string; createdAt: number; requestId: string };
type Request = { id: string; version: Version; requestedBy: string; runId: string; createdAt: number; stale: boolean };
type Event = {
  id: bigint; kind: string; outcome: string; host: string; method: string; httpStatus: number; runId: string; actor: string;
  userId: string; at: number; principal?: Principal; reason: string;
};

/** 32 uses, newest first: the CRM sync's hourly pushes, the report, refusals and Alex's own agent chat. */
function seedEvents(now: number): Event[] {
  const out: Event[] = [];
  let id = 900n;
  const add = (e: Omit<Event, "id">) => out.push({ ...e, id: id-- });
  const sent = (ago: number, method: string, status: number, version: Version, runId: string, userId = "user-jon") =>
    add({ kind: "sent", outcome: "sent", host: ATTIO_HOST, method, httpStatus: status, runId, actor: "worker", userId, at: now - ago, principal: principalOf(version), reason: "" });
  sent(12 * MINUTE, "PUT", 200, CRM_SYNC, "shop-wf-crm-0412");
  sent(12 * MINUTE + 4_000, "PUT", 200, CRM_SYNC, "shop-wf-crm-0412");
  add({ kind: "denied", outcome: "denied", host: "", method: "", httpStatus: 0, runId: "shop-wf-enrich-0007", actor: "worker", userId: "user-maya", at: now - 25 * MINUTE, principal: principalOf(LEAD_ENRICH), reason: "not_granted" });
  add({ kind: "grant_requested", outcome: "", host: "", method: "", httpStatus: 0, runId: "shop-wf-enrich-0007", actor: "worker", userId: "user-maya", at: now - 25 * MINUTE + 500, principal: principalOf(LEAD_ENRICH), reason: "" });
  add({ kind: "sent", outcome: "sent", host: ATTIO_HOST, method: "POST", httpStatus: 200, runId: "shop-chat-run-0031", actor: `user:${APP_USER.id}`, userId: APP_USER.id, at: now - 50 * MINUTE, reason: "" });
  sent(72 * MINUTE, "PUT", 429, CRM_SYNC, "shop-wf-crm-0411");
  sent(72 * MINUTE + 2_000, "PUT", 200, CRM_SYNC, "shop-wf-crm-0411");
  add({ kind: "denied", outcome: "denied", host: "", method: "", httpStatus: 0, runId: "shop-wf-crmp-0002", actor: "worker", userId: "user-priya", at: now - 3 * HOUR, principal: principalOf(CRM_PROJECT), reason: "not_granted" });
  add({ kind: "grant_requested", outcome: "", host: "", method: "", httpStatus: 0, runId: "shop-wf-crmp-0002", actor: "worker", userId: "user-priya", at: now - 3 * HOUR + 500, principal: principalOf(CRM_PROJECT), reason: "" });
  // The request was refused before it was sent: the audit keeps the host it was aimed at, and nothing came back.
  add({ kind: "denied", outcome: "denied", host: "app.attio.com", method: "POST", httpStatus: 0, runId: "shop-chat-run-0029", actor: `user:${APP_USER.id}`, userId: APP_USER.id, at: now - 4 * HOUR, reason: "host_not_allowed" });
  for (let i = 0; i < 18; i++) {
    const ago = (5 + i) * HOUR;
    sent(ago, i % 3 === 0 ? "POST" : "PUT", i === 7 ? 502 : i % 5 === 0 ? 201 : 200, CRM_SYNC, `shop-wf-crm-${String(410 - i).padStart(4, "0")}`);
  }
  sent(2 * DAY, "POST", 200, WEEKLY_REPORT, "shop-wf-report-0006", APP_USER.id);
  add({ kind: "grant_created", outcome: "", host: "", method: "", httpStatus: 0, runId: "", actor: `user:${APP_USER.id}`, userId: APP_USER.id, at: now - 2 * DAY - HOUR, principal: principalOf(WEEKLY_REPORT), reason: "" });
  add({ kind: "grant_created", outcome: "", host: "", method: "", httpStatus: 0, runId: "", actor: "user:user-jon", userId: "user-jon", at: now - 6 * DAY, principal: principalOf(CRM_SYNC), reason: "" });
  add({ kind: "grant_revoked", outcome: "", host: "", method: "", httpStatus: 0, runId: "", actor: "user:user-jon", userId: "user-jon", at: now - 6 * DAY - HOUR, principal: { ...principalOf(CRM_SYNC), definitionDigest: `wfc1:${hex("71c0e4")}` }, reason: "" });
  return out;
}

/** The workflows the grant dialog lists: Alex's saved ones (with ids) and shop's project files. */
const listedWorkflows = () => {
  const item = (name: string, title: string, source: "user" | "project", draftId?: string) => ({
    name, filename: name, title, description: "", stepCount: 3, source, nodes: [], edges: [], inputs: {}, outputs: {}, isHidden: false,
    hasPresetGroups: false, needsMachine: [], automationOnly: false, status: WorkflowDraftStatus.COMPLETE, validationErrors: [], triggers: [],
    permissions: [], updatedAt: isoAgo(3 * HOUR),
    ...(draftId ? { draftId, orgId: DEMO_ORG } : {}),
    // A project workflow's file, as the server reports it: the path a grant names it by.
    ...(source === "project" ? { path: `.reliant/workflows/${name}.yaml` } : {}),
  });
  return [
    item("crm-sync", "CRM sync to Attio", "user", "shop-wfd-crm-sync"),
    item("nightly-ci-triage", "Nightly CI triage", "user", "shop-wfd-nightly"),
    item("weekly-pipeline-report", "Weekly pipeline report", "project"),
    item("crm-sync", "CRM sync (project copy)", "project"),
    item("attio-upsert", "Upsert a company in Attio", "project"),
  ];
};

export function connectionAccessOverlay(variant: ConnectionAccessVariant): FixturePack {
  return connectionAccessWorld(variant).pack;
}

/** A connection-access overlay, and `edit`: change a workflow (by its id or path), as an edit saved mid-review would. */
export function connectionAccessWorld(variant: ConnectionAccessVariant): { pack: FixturePack; edit: (workflowIdOrPath: string) => void } {
  const name = variant === "full" ? "connection-access" : `connection-access-${variant}`;
  const edits = new Map<Version, number>();
  const digestOf = (v: Version) => (edits.has(v) ? `wfc1:${hex(`ed17${edits.get(v)}${v.digest.slice(5, 20)}`)}` : v.digest);
  const yamlOf = (v: Version) => (edits.has(v) ? v.yaml.replace(/^description: .*$/m, (line) => `${line} (edited)`) : v.yaml);
  const edit = (ref: string) => {
    const v = VERSIONS.find((x) => x.workflowId === ref || x.path === ref);
    if (v) edits.set(v, (edits.get(v) ?? 0) + 1);
  };
  const now = demoNow();
  const seeded = variant !== "empty";
  let grants: Grant[] = seeded
    ? [
        { id: "shop-grant-crm", principal: { case: "workflow", value: principalOf(CRM_SYNC) }, grantedBy: "user-jon", createdAt: now - 6 * DAY, requestId: "" },
        { id: "shop-grant-report", principal: { case: "workflow", value: principalOf(WEEKLY_REPORT) }, grantedBy: APP_USER.id, createdAt: now - 2 * DAY - HOUR, requestId: "" },
      ]
    : [];
  let requests: Request[] = seeded
    ? [
        { id: "shop-req-enrich", version: LEAD_ENRICH, requestedBy: "user-maya", runId: "shop-wf-enrich-0007", createdAt: now - 25 * MINUTE, stale: false },
        { id: "shop-req-crmp", version: CRM_PROJECT, requestedBy: "user-priya", runId: "shop-wf-crmp-0002", createdAt: now - 3 * HOUR, stale: true },
      ]
    : [];
  const events = seeded ? seedEvents(now) : [];
  let nextGrant = 1;

  const grantMessage = (g: Grant) => ({
    id: g.id, connectionId: ATTIO_CONNECTION_ID, principal: g.principal, grantedBy: g.grantedBy, createdAt: timestampFromMs(g.createdAt), requestId: g.requestId,
  });
  const requestMessage = (r: Request, status = ConnectionGrantRequestStatus.PENDING) => ({
    id: r.id, connectionId: ATTIO_CONNECTION_ID, workflow: principalOf(r.version), requestedBy: r.requestedBy, runId: r.runId, status, createdAt: timestampFromMs(r.createdAt),
  });
  const notFound = () => new ConnectError("connection not found", Code.NotFound);
  const isAttio = (id: string) => id === ATTIO_CONNECTION_ID;
  const baseList = connectionHandlers()[`${ConnectionService.typeName}/ListConnections`]!;
  const baseInbox = inboxHandlers()[`${InboxService.typeName}/ListInbox`]!;
  const baseApprovals = chatHandlers()[`${ApprovalService.typeName}/ListApprovalsByChat`]!;
  const grantWorkflow = (v: Version) => ({
    source: v.source === WorkflowSource.ACCOUNT ? "account" : "project",
    workflowId: v.workflowId ?? "", projectId: v.projectId ?? "", path: v.path ?? "", definitionDigest: v.digest, displayName: v.name,
  });
  // The Inbox lists each pending request to the connection's admins (never to a member), newest last.
  const grantInboxItems = () =>
    variant === "member"
      ? []
      : requests.map((r) => ({
          kind: InboxItemKind.CONNECTION_GRANT_REQUEST, category: InboxCategory.NEEDS_YOU, itemId: `connection_grant_request:${r.id}`,
          waitingSince: new Date(r.createdAt).toISOString(),
          payload: {
            case: "connectionGrantRequest" as const,
            value: { requestId: r.id, connectionId: ATTIO_CONNECTION_ID, connectionName: "Attio", orgId: DEMO_ORG, workflow: grantWorkflow(r.version), requestedBy: r.requestedBy },
          },
        }));

  const listEvents = (req: ListConnectionEventsRequest) => {
    let rows = events;
    // A member reads their own rows only, as the server answers them.
    if (variant === "member") rows = rows.filter((e) => e.userId === APP_USER.id);
    if (req.kinds.length > 0) rows = rows.filter((e) => req.kinds.includes(e.kind));
    if (req.since) {
      const since = Number(req.since.seconds) * 1000;
      rows = rows.filter((e) => e.at >= since);
    }
    if (req.runId) rows = rows.filter((e) => e.runId === req.runId);
    const offset = Number(req.pageToken || "0");
    const limit = req.limit > 0 ? req.limit : 50;
    const page = rows.slice(offset, offset + limit);
    return {
      events: page.map((e) => ({
        id: e.id, connectionId: ATTIO_CONNECTION_ID, kind: e.kind, runId: e.runId, nodeId: "", toolCallId: "", actor: e.actor,
        at: new Date(e.at).toISOString(), userId: e.userId, host: e.host, method: e.method, httpStatus: e.httpStatus, outcome: e.outcome,
        grantId: "", reason: e.reason, ...(e.principal ? { principal: e.principal } : {}),
      })),
      nextPageToken: offset + limit < rows.length ? String(offset + limit) : "",
    };
  };

  const decideRefusal = () =>
    new ConnectError(
      "the workflow changed since this request; the next run will file a new one",
      Code.FailedPrecondition,
      { "x-forge-error-reason": STALE_REASON },
    );

  const pack = defineFixturePack({
    name,
    answers: [
      ConnectionService.method.grantConnection,
      ConnectionService.method.revokeConnectionGrant,
      ConnectionService.method.setAttendedAgentAccess,
      ConnectionService.method.decideConnectionGrantRequest,
    ],
    scenario: {
      ...serve(ConnectionService, {
        listConnections: async (req) => {
          const base = (await baseList(req)) as ListConnectionsResponse;
          const list = req.integrationId && req.integrationId !== "http" ? [] : [attio()];
          return { connections: [...base.connections, ...list] };
        },
        getConnection: (req) => {
          if (!isAttio(req.id)) throw notFound();
          return { connection: attio() };
        },
        listConnectionGrants: (req) => {
          if (!isAttio(req.connectionId)) throw notFound();
          if (variant === "member") throw new ConnectError("only an owner or admin of Acme may list its grants", Code.PermissionDenied);
          return { grants: grants.map(grantMessage) };
        },
        listConnectionGrantRequests: (req) => {
          if (variant === "member") return { requests: [], nextPageToken: "" };
          // The org's requests (owner_org_id), or one connection's: Alex has no personal connection in grants mode.
          if (!req.connectionId && !req.ownerOrgId) return { requests: [], nextPageToken: "" };
          if (req.connectionId && !isAttio(req.connectionId)) return { requests: [], nextPageToken: "" };
          return { requests: requests.map((r) => requestMessage(r)), nextPageToken: "" };
        },
        listConnectionEvents: (req) => {
          if (!isAttio(req.id)) return { events: [], nextPageToken: "" };
          return listEvents(req);
        },
        previewWorkflowDigest: (req) => {
          // A request's review previews the workflow as its run had it; a request decided meanwhile is gone.
          const asked = req.requestId ? requests.find((r) => r.id === req.requestId) : undefined;
          if (req.requestId && !asked) throw new ConnectError("access request not found", Code.NotFound);
          const v = asked?.version ?? versionOf(req.workflow);
          if (!v) throw new ConnectError("no workflow at that path in this project", Code.NotFound);
          const children = CHILDREN[v.workflowId ?? ""] ?? [];
          const root = { workflowRef: rootRefOf(v), source: v.source === WorkflowSource.ACCOUNT ? "user" : "project", path: v.path ?? "", yaml: yamlOf(v) };
          const definitions = [root, ...children];
          const presets = PRESETS[v.workflowId ?? ""] ?? [];
          const base = {
            yaml: root.yaml,
            references: definitions.flatMap((d) => referencesOf(d.yaml, d.workflowRef)),
            displayName: v.name,
            definitions,
            presets,
            presetsCovered: presets.length > 0,
          };
          // An account workflow that runs others has a digest only inside a project (its run's, or the hint).
          if (!asked && v.source === WorkflowSource.ACCOUNT && children.length > 0 && !req.workflow?.projectId) {
            return { ...base, definitionDigest: "", digestUnavailableReason: "unfrozen_catalog" };
          }
          return { ...base, definitionDigest: digestOf(v), digestUnavailableReason: "" };
        },
        grantConnection: (req) => {
          const v = versionOf(req.workflow);
          if (!v) throw new ConnectError("no such workflow", Code.NotFound);
          if (!req.reviewedDigest) {
            throw new ConnectError("a grant names the digest that was reviewed", Code.FailedPrecondition, { "x-forge-error-reason": REVIEW_REQUIRED_REASON });
          }
          if (req.reviewedDigest !== digestOf(v)) {
            throw new ConnectError("the workflow changed since it was reviewed", Code.FailedPrecondition, { "x-forge-error-reason": DIGEST_CHANGED_REASON });
          }
          grants = grants.filter((g) => !(g.principal.case === "workflow" && versionOf(g.principal.value) === v));
          const grant: Grant = { id: `shop-grant-new-${nextGrant++}`, principal: { case: "workflow", value: { ...principalOf(v), definitionDigest: digestOf(v) } }, grantedBy: APP_USER.id, createdAt: demoNow(), requestId: "" };
          grants = [...grants, grant];
          return { grant: grantMessage(grant) };
        },
        revokeConnectionGrant: (req) => {
          const grant = grants.find((g) => g.id === req.grantId);
          grants = grants.filter((g) => g.id !== req.grantId);
          return grant ? { grant: { ...grantMessage(grant), revokedAt: timestampFromMs(demoNow()), revokedBy: APP_USER.id } } : {};
        },
        setAttendedAgentAccess: (req) => {
          grants = grants.filter((g) => g.principal.case !== "attendedAgent");
          if (!req.enabled) return {};
          const grant: Grant = { id: "shop-grant-agents", principal: { case: "attendedAgent", value: {} }, grantedBy: APP_USER.id, createdAt: demoNow(), requestId: "" };
          grants = [...grants, grant];
          return { grant: grantMessage(grant) };
        },
        decideConnectionGrantRequest: (req) => {
          const request = requests.find((r) => r.id === req.id);
          if (!request) throw new ConnectError("no pending request", Code.NotFound);
          if (req.approve && !req.reviewedDigest) {
            throw new ConnectError("review the workflow before approving it", Code.FailedPrecondition, { "x-forge-error-reason": REVIEW_REQUIRED_REASON });
          }
          if (req.approve && req.reviewedDigest !== request.version.digest) {
            throw new ConnectError("the version reviewed is not the one requested", Code.FailedPrecondition, { "x-forge-error-reason": MISMATCH_REASON });
          }
          requests = requests.filter((r) => r.id !== req.id);
          if (!req.approve) return { request: requestMessage(request, ConnectionGrantRequestStatus.DENIED) };
          if (request.stale) throw decideRefusal();
          const grant: Grant = { id: `shop-grant-new-${nextGrant++}`, principal: { case: "workflow", value: principalOf(request.version) }, grantedBy: APP_USER.id, createdAt: demoNow(), requestId: request.id };
          grants = [...grants, grant];
          return { request: requestMessage(request, ConnectionGrantRequestStatus.APPROVED), grant: grantMessage(grant) };
        },
      }),
      ...serve(InboxService, {
        listInbox: async (req) => {
          const base = (await baseInbox(req)) as ListInboxResponse;
          // Requests name no project: a project-scoped read does not list them, nor a categories read that leaves out NEEDS_YOU.
          if (req.projectId || (req.categories.length > 0 && !req.categories.includes(InboxCategory.NEEDS_YOU))) return base;
          const added = grantInboxItems();
          const limit = req.limit ?? 100;
          const { $typeName: _type, $unknown: _unknown, items, ...counts } = base;
          return { ...counts, items: [...added, ...items].slice(0, limit), hasInformational: counts.hasInformational || added.length > 0 };
        },
      }),
      ...serve(ApprovalService, {
        listApprovalsByChat: async (req) => {
          const base = (await baseApprovals(req)) as ListApprovalsByChatResponse;
          const enrich = requests.find((r) => r.id === "shop-req-enrich");
          if (req.chatId !== GRANT_CARD_CHAT || !enrich) return base;
          const card = {
            id: "shop-appr-grant-enrich", chatId: GRANT_CARD_CHAT, approvalType: ApprovalType.TOOL_CALL, entityId: "connection_grant_request:shop-req-enrich",
            status: ApprovalStatus.PENDING, title: "Waiting for an org admin to grant Attio to Enrich new leads.", createdAt: new Date(enrich.createdAt).toISOString(),
            connectionGrant: {
              requestId: enrich.id, connectionId: ATTIO_CONNECTION_ID, connectionName: "Attio", orgId: DEMO_ORG, ownerUserId: "",
              workflow: grantWorkflow(enrich.version), requestedBy: enrich.requestedBy, runId: enrich.runId,
              requestedAt: new Date(enrich.createdAt).toISOString(), status: ConnectionGrantCardStatus.PENDING,
            },
          };
          return { approvals: [...base.approvals, card], total: base.total + 1 };
        },
      }),
      ...serve(WorkflowService, {
        listWorkflows: () => {
          const workflows = listedWorkflows();
          return { workflows, total: workflows.length, invalidWorkflows: [] };
        },
      }),
      ...serve(SharingService, {
        listSharedWorkflowDrafts: () => ({
          workflows: [
            {
              id: "shop-wfd-lead-enrich", slug: "enrich-new-leads", name: "Enrich new leads", userId: "user-maya", orgId: DEMO_ORG,
              status: WorkflowDraftStatus.COMPLETE, viewerAccess: true, sharedAt: isoAgo(2 * DAY), updatedAt: isoAgo(HOUR), definition: LEAD_ENRICH_YAML,
            },
          ],
        }),
      }),
      ...(variant === "member"
        ? serve(OrganizationService, {
            listMyOrganizations: () => ({
              organizations: [{ id: DEMO_ORG, name: "Acme", slug: "acme", role: "member", isOwner: false, isDefault: true }],
              defaultOrgId: DEMO_ORG,
            }),
          })
        : {}),
    },
  });
  return { pack, edit };
}
