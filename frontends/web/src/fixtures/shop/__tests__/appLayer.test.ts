// Copyright (c) 2025 Reliant Labs

/**
 * The shop pack's app layer (app.ts): every key it answers answers over the
 * fixture transport with a schema-valid message that survives the wire, its
 * static JSON loads strictly on the pack clock, its streams stay open until
 * aborted, and the demo pack (index.ts) never reaches it.
 */

import { readFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

import { create, equals, fromBinary, isMessage, toBinary, type DescMessage, type DescMethod, type DescMethodStreaming, type DescMethodUnary, type DescService } from "@bufbuild/protobuf";
import { MethodOptions_IdempotencyLevel, timestampMs } from "@bufbuild/protobuf/wkt";
import { createClient, createRouterTransport, type Transport } from "@connectrpc/connect";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { createSourceFile, isCallExpression, isExportDeclaration, isImportDeclaration, isStringLiteral, ScriptTarget, SyntaxKind, type Node } from "typescript";

import { BillingService } from "@/gen/controlplane/services/billing/v1/billing_pb";
import { GitCredentialService } from "@/gen/controlplane/services/git_credential/v1/git_credential_pb";
import { ObservabilityBillingService } from "@/gen/controlplane/services/observability_billing/v1/observability_billing_pb";
import { DaemonService } from "@/gen/controlplane/services/daemon/v1/daemon_pb";
import { LLMGatewayService } from "@/gen/controlplane/services/llm_gateway/v1/llm_gateway_pb";
import { OrganizationService } from "@/gen/controlplane/services/organization/v1/organization_pb";
import { UserService } from "@/gen/controlplane/services/user/v1/user_pb";
import { ApprovalService } from "@/gen/reliant/v1/approval_pb";
import { AttachmentService, GetAttachmentResponseSchema } from "@/gen/reliant/v1/attachment_pb";
import { BackgroundService } from "@/gen/reliant/v1/background_pb";
import { CatalogService } from "@/gen/reliant/v1/catalog_pb";
import { ChatService, ListMessagesResponseSchema } from "@/gen/reliant/v1/chat_pb";
import { ConnectorService } from "@/gen/reliant/v1/connector_pb";
import { DaemonRegistryService } from "@/gen/reliant/v1/daemon_registry_pb";
import { ForgeService } from "@/gen/reliant/v1/forge_pb";
import { GtmService } from "@/gen/reliant/v1/gtm_pb";
import { InboxCategory, InboxItemKind, InboxService } from "@/gen/reliant/v1/inbox_pb";
import { MCPService } from "@/gen/reliant/v1/mcp_pb";
import { PresetService } from "@/gen/reliant/v1/preset_pb";
import { ProjectGroupService } from "@/gen/reliant/v1/project_group_pb";
import { ListProjectsWithAppsResponseSchema, ProjectService } from "@/gen/reliant/v1/project_pb";
import { ProviderAccountService } from "@/gen/reliant/v1/provider_account_pb";
import { QuestionService } from "@/gen/reliant/v1/question_pb";
import { RunService } from "@/gen/reliant/v1/run_pb";
import { SettingsService } from "@/gen/reliant/v1/settings_pb";
import { ConnectionService } from "@/gen/reliant/v1/connection_pb";
import { SharingService } from "@/gen/reliant/v1/sharing_pb";
import { StreamingService } from "@/gen/reliant/v1/streaming_pb";
import { SystemService } from "@/gen/reliant/v1/system_pb";
import { TriggerService } from "@/gen/reliant/v1/trigger_pb";
import { WaitService } from "@/gen/reliant/v1/wait_pb";
import { WorkService } from "@/gen/reliant/v1/work_pb";
import { WorkflowService } from "@/gen/reliant/v1/workflow_pb";
import { WorktreeService } from "@/gen/reliant/v1/worktree_pb";

import checkoutTotal from "../data/attachments/checkout-total.json?raw";
import catalog from "../data/catalog.json?raw";
import cartTotals from "../data/transcripts/cart-totals.json?raw";
import loadTest from "../data/transcripts/load-test.json?raw";
import stripeSdk from "../data/transcripts/stripe-sdk.json?raw";
import subAgents from "../data/transcripts/sub-agents.json?raw";
import taxRates from "../data/transcripts/tax-rates.json?raw";
import { createFixtureTransport } from "../../transport";
import { APP_LAYER_ANSWERS, appLayerScenarioHandlers, createShopAppTransport, shopAppPack } from "../app";
import { FAKE_MCP_HEADER } from "../handlers/reliant/mcp";
import { chatStreamEvents, streamingImpl } from "../handlers/reliant/streaming";
import { SHOP_READ_ONLY_MESSAGE, shopScenario } from "../index";
import { DATA_ANCHOR, decodeFixtureJson, packJson } from "../packJson";
import { HOUR, demoNow, resetDemoNowForTests } from "../shopStory";
import { CHAT_IDS, PROJECT_IDS, WORKTREE_IDS } from "../workspace";

const FIXED_NOW = Date.UTC(2026, 10, 18, 15, 30);

const SERVICES: DescService[] = [
  ApprovalService, AttachmentService, CatalogService, ChatService, DaemonRegistryService, ForgeService, MCPService, ProjectService, QuestionService, RunService,
  SettingsService, StreamingService, TriggerService, WorkflowService, WorktreeService, BillingService, UserService, ObservabilityBillingService,
  BackgroundService, ConnectionService, ConnectorService, InboxService, PresetService, ProviderAccountService, SharingService, SystemService, GtmService,
  DaemonService, LLMGatewayService, OrganizationService, GitCredentialService, ProjectGroupService, WaitService, WorkService,
];
const METHODS = new Map<string, DescMethod>(SERVICES.flatMap((s) => s.methods.map((m) => [`${s.typeName}/${m.name}`, m] as const)));

/** What the app layer answers: phase 2's Appendix A b-rl and b-cp rows, plus the observability usage the visual harness answers and forge's reports the console preview reads. */
const RELIANT_KEYS = [
  "ApprovalService/ListApprovalsByChat", "AttachmentService/GetAttachment", "BackgroundService/ListProcesses", "CatalogService/ListAvailableModels",
  "CatalogService/ListModels", "CatalogService/SearchCatalog", "ChatService/GetChat", "ChatService/GetWorkflowExecutions", "ChatService/ListArchivedChats",
  "ChatService/ListChatProjects", "ChatService/ListChats", "ChatService/ListMessages", "ChatService/ListQueuedAgentMessages", "ConnectorService/ListConnectors",
  "DaemonRegistryService/GetMachineDrives", "DaemonRegistryService/GetMachineHistory", "DaemonRegistryService/ListDaemons", "InboxService/ListInbox", "PresetService/GetDefaultPresetsBatch", "PresetService/ListPresetsForWorkflow",
  "ProjectGroupService/ListProjectGroups", "ProjectService/ListDeletedProjects", "ProjectService/ListProjectDaemons", "ProviderAccountService/GetChatProviderAccount", "ProviderAccountService/ListProviderAccounts",
  "SettingsService/GetPreferences", "SettingsService/GetShortcuts", "SharingService/ListChatsGrantedToMe", "SharingService/ListSharedChats", "StreamingService/StreamOrgUpdates",
  "SystemService/Version", "WorkflowService/GetWorkflow", "MCPService/ListRecommended", "MCPService/ListServers", "ForgeService/GetEnvShape", "ForgeService/GetEnvStatus", "ForgeService/GetTopology", "ProjectService/GetProject", "ProjectService/ListProjects", "ProjectService/ListProjectsWithApps",
  "QuestionService/ListAsyncQuestions", "QuestionService/ListPendingQuestions", "RunService/LastRunPerWorkflow", "RunService/ListRuns",
  "SettingsService/GetConfigHealth", "SettingsService/GetPrivacySettings", "SettingsService/GetProviderStatuses", "SettingsService/ListSettings",
  "StreamingService/StreamChatUpdates", "StreamingService/StreamUserUpdates", "TriggerService/GetTrigger", "TriggerService/ListTriggers", "WorkflowService/ListWorkflows",
  "WorktreeService/GetWorktree", "WorktreeService/ListWorktrees",
  // The public demo's Agents pages: Connectors' integrations, a thread's and a run's workflow.
  "ConnectionService/ListIntegrations", "ConnectionService/ListConnections", "ConnectionService/GetConnection",
  "ChatService/GetThreadWorkflowInputs", "ChatService/GetWorkflowNodeExecutions",
  // A chat's waits (wait_for): none in the pack; the chat-waits overlay has some.
  "WaitService/ListWaits",
].map((k) => `reliant.v1.${k}`);
/** GtmService: its reads and in-memory writes are exercised in gtm.test.ts, which asks each with a request that names the sample org. */
const GTM_KEYS = GtmService.methods.map((m) => `reliant.v1.GtmService/${m.name}`);
/** WorkService: only the gate is in the app pack, answering off; the `work` overlay answers the rest. */
const WORK_KEYS = ["reliant.v1.WorkService/GetWorkAccess"];
const CONTROL_PLANE_KEYS = [
  ...["GetCurrentUserBillingEmail", "GetCurrentUserComputeEligibility", "GetCurrentUserComputeSubscription", "GetCurrentUserComputeUsage",
    "GetCurrentUserReliantOverview", "GetCurrentUserSubscription", "GetCurrentUserUsageBilling", "GetCurrentUserWalletAutoRecharge", "GetCurrentUserWalletOverview",
    "GetProjectCost", "GetSandboxTrialStatus", "GetStorageUsage", "ListCurrentUserInvoices", "ListOrganizationUsage", "ListPlans"].map((m) => `controlplane.v1.BillingService/${m}`),
  "controlplane.v1.UserService/GetCurrentUser",
  "controlplane.v1.OrganizationService/ListMembers",
  "controlplane.v1.LLMGatewayService/GetLLMSpend",
  "controlplane.v1.DaemonService/GetDaemon",
  "controlplane.v1.DaemonService/ListPortAccessRules",
  "observability_billing.v1.ObservabilityBillingService/GetObservabilityLimits",
  "observability_billing.v1.ObservabilityBillingService/GetObservabilityUsage",
  "controlplane.v1.GitCredentialService/GetGitCredential",
  "controlplane.v1.OrganizationService/ListGitHubAppInstallations",
  "controlplane.v1.OrganizationService/ListLinkableGitHubAppInstallations",
];

/** The request each key is asked with: one that names something the story has. */
const REQUESTS: Record<string, Record<string, unknown>> = {
  "reliant.v1.ApprovalService/ListApprovalsByChat": { chatId: CHAT_IDS.cartTotals },
  "reliant.v1.AttachmentService/GetAttachment": { id: "att-c1-img" },
  "reliant.v1.ChatService/GetChat": { chatId: CHAT_IDS.cartTotals },
  "reliant.v1.ChatService/GetWorkflowExecutions": { chatId: CHAT_IDS.cartTotals },
  "reliant.v1.ChatService/ListMessages": { chatId: CHAT_IDS.cartTotals },
  "reliant.v1.ForgeService/GetEnvShape": { projectId: PROJECT_IDS.shop, env: "prod" },
  "reliant.v1.ForgeService/GetEnvStatus": { projectId: PROJECT_IDS.shop, env: "prod" },
  "reliant.v1.ForgeService/GetTopology": { projectId: PROJECT_IDS.shop },
  "reliant.v1.ProjectService/GetProject": { projectId: PROJECT_IDS.shop },
  "reliant.v1.QuestionService/ListAsyncQuestions": { chatId: CHAT_IDS.cartTotals },
  "reliant.v1.StreamingService/StreamChatUpdates": { chatId: CHAT_IDS.cartTotals },
  "reliant.v1.TriggerService/GetTrigger": { id: "shop-trg-nightly" },
  "reliant.v1.WorktreeService/GetWorktree": { worktreeId: WORKTREE_IDS.main },
  "controlplane.v1.BillingService/GetProjectCost": { projectId: "shop" },
  "reliant.v1.ChatService/ListChatProjects": { chatId: CHAT_IDS.cartTotals },
  "reliant.v1.ProviderAccountService/GetChatProviderAccount": { chatId: CHAT_IDS.cartTotals },
  "reliant.v1.WorkflowService/GetWorkflow": { projectId: PROJECT_IDS.shop, name: "builtin://agent" },
  "controlplane.v1.OrganizationService/ListMembers": { orgId: "org-acme" },
  "controlplane.v1.DaemonService/GetDaemon": { daemonId: "shop-d-cloud" },
  "controlplane.v1.DaemonService/ListPortAccessRules": { daemonId: "shop-d-cloud" },
  "reliant.v1.ConnectionService/GetConnection": { id: "shop-conn-github" },
  "reliant.v1.ChatService/GetThreadWorkflowInputs": { chatId: CHAT_IDS.cartTotals, threadId: "th-c1-review" },
  "reliant.v1.ChatService/GetWorkflowNodeExecutions": { chatId: CHAT_IDS.cartTotals, workflowId: "wf-c1-review" },
  "controlplane.v1.OrganizationService/ListGitHubAppInstallations": { orgId: "org-acme" },
  "controlplane.v1.OrganizationService/ListLinkableGitHubAppInstallations": { orgId: "org-acme" },
};

/** The app pack, served as fixture mode serves it (today's read-only classifier, the pack clock). */
const appTransport = (): Transport => createFixtureTransport({ pack: shopAppPack({ now: FIXED_NOW }), now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE });

/** A message survives the wire: binary out and back in is the same message. */
function expectWireSafe(schema: DescMessage, message: unknown) {
  expect(isMessage(message, schema)).toBe(true);
  const back = fromBinary(schema, toBinary(schema, message as never));
  expect(equals(schema, back, message as never)).toBe(true);
}

const pendingFor = (ms: number) => new Promise((resolve) => setTimeout(() => resolve("still open"), ms));

beforeEach(() => resetDemoNowForTests());

describe("the app layer", () => {
  it("answers exactly the app's keys, each naming a real rpc", () => {
    const keys = Object.keys(appLayerScenarioHandlers()).sort();
    expect(keys).toEqual([...RELIANT_KEYS, ...CONTROL_PLANE_KEYS, ...GTM_KEYS, ...WORK_KEYS].sort());
    for (const key of keys) expect(METHODS.has(key), key).toBe(true);
    expect(RELIANT_KEYS).toHaveLength(61);
  });

  it.each([...RELIANT_KEYS, ...CONTROL_PLANE_KEYS].filter((k) => METHODS.get(k)?.methodKind === "unary"))("%s answers a schema-valid, wire-safe message", async (key) => {
    const method = METHODS.get(key)!;
    const res = await appTransport().unary(method as DescMethodUnary, undefined, undefined, undefined, create(method.input, REQUESTS[key] as never), undefined);
    expectWireSafe(method.output, res.message);
  });

  it.each(RELIANT_KEYS.filter((k) => METHODS.get(k)?.methodKind === "server_streaming"))("%s yields its frames, then stays open", async (key) => {
    const method = METHODS.get(key)!;
    async function* one() {
      yield create(method.input, REQUESTS[key] as never);
    }
    const res = await appTransport().stream(method as DescMethodStreaming, undefined, undefined, undefined, one(), undefined);
    const it = res.message[Symbol.asyncIterator]();
    const frames = key.endsWith("StreamChatUpdates") ? 2 : 1;
    for (let i = 0; i < frames; i++) {
      const next = await it.next();
      expect(next.done).toBe(false);
      expectWireSafe(method.output, next.value);
    }
    expect(await Promise.race([it.next(), pendingFor(30)])).toBe("still open");
  });

  it("serves the demo pack under it", () => {
    const pack = shopAppPack({ now: FIXED_NOW });
    expect(pack.extends?.map((layer) => layer.name)).toEqual(["shop"]);
    const scenario = pack.scenario;
    const resolved = typeof scenario === "function" ? scenario({ now: demoNow, idPrefix: "", id: (s) => s, data: {} }) : scenario;
    expect(Object.keys(resolved ?? {}).sort()).toEqual(Object.keys(appLayerScenarioHandlers()).sort());
    expect(Object.keys(shopScenario().handlers).length).toBeGreaterThan(0);
  });

  it("answers its named side-effecting and bearer-link reads under readOnly: true, and refuses a write", async () => {
    const strict = createFixtureTransport({ pack: shopAppPack({ now: FIXED_NOW }), now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE });
    for (const key of APP_LAYER_ANSWERS.filter((k) => !GTM_KEYS.includes(k))) {
      const method = METHODS.get(key)!;
      const res = await strict.unary(method as DescMethodUnary, undefined, undefined, undefined, create(method.input, REQUESTS[key] as never), undefined);
      expectWireSafe(method.output, res.message);
    }
    await expect(createClient(ChatService, strict).deleteChat({ chatId: CHAT_IDS.cartTotals })).rejects.toThrow(SHOP_READ_ONLY_MESSAGE);
  });

  it.each([false, true])("refuses app-layer mutations without forwarding them to real services (passthrough: %s)", async (passthrough) => {
    const unary = vi.fn<Transport["unary"]>();
    const stream = vi.fn<Transport["stream"]>();
    const transport = createShopAppTransport({ now: FIXED_NOW, passthrough: passthrough ? { fallback: { unary, stream } as unknown as Transport } : undefined });
    // Prove the public demo's app layer is selected, not just an unavailable service.
    const chats = createClient(ChatService, transport);
    expect((await chats.listMessages({ chatId: CHAT_IDS.cartTotals })).messages.length).toBeGreaterThan(0);
    // Exercise writes across the app services, not just a hand-picked delete.
    const mutations = SERVICES.flatMap((service) => service.methods).filter((method) =>
      method.methodKind === "unary" && (/^(Create|Update|Delete)/.test(method.name) || GTM_KEYS.includes(`${method.parent.typeName}/${method.name}`)) &&
      method.proto.options?.idempotencyLevel !== MethodOptions_IdempotencyLevel.NO_SIDE_EFFECTS,
    );
    expect(mutations.length).toBeGreaterThan(0);
    for (const method of mutations) {
      await expect(transport.unary(method as DescMethodUnary, undefined, undefined, undefined, create(method.input), undefined)).rejects.toThrow(SHOP_READ_ONLY_MESSAGE);
    }
    expect(unary).not.toHaveBeenCalled();
    expect(stream).not.toHaveBeenCalled();
  });

  it("tells the fixture chat's story: the transcript without the client-only failed send, the stream with it", async () => {
    const client = createClient(ChatService, appTransport());
    const { messages } = await client.listMessages({ chatId: CHAT_IDS.cartTotals });
    expect(messages.some((m) => m.id.startsWith("optimistic-"))).toBe(false);
    const snapshot = chatStreamEvents(CHAT_IDS.cartTotals)[0].event;
    expect(snapshot.case === "snapshot" && snapshot.value.messages.some((m) => m.id.startsWith("optimistic-"))).toBe(true);
    expect(snapshot.case === "snapshot" && snapshot.value.otherUpdates).toHaveLength(2);
    const sub = await client.listMessages({ chatId: CHAT_IDS.cartTotals, threadId: "th-review-1" });
    expect(sub.messages.map((m) => m.thread)).toEqual(["th-review-1"]);
  });

  it("lists in the Inbox what the story already shows: the chat's approval and questions, and the failing automation", async () => {
    const transport = appTransport();
    const inbox = await createClient(InboxService, transport).listInbox({});
    expect(inbox.items.map((i) => i.kind)).toEqual([InboxItemKind.APPROVAL, InboxItemKind.QUESTION, InboxItemKind.QUESTION, InboxItemKind.AUTOMATION_FAILING]);
    expect([inbox.blockingCount, inbox.hasInformational]).toEqual([2, true]);
    // The badge's counts-only read agrees, and docs has nothing waiting.
    const counts = await createClient(InboxService, transport).listInbox({ limit: 0 });
    expect([counts.items.length, counts.blockingCount]).toEqual([0, 2]);
    expect(await createClient(InboxService, transport).listInbox({ projectId: PROJECT_IDS.docs })).toMatchObject({ items: [], blockingCount: 0, otherProjectsCount: 4 });
    // A machine's page asks for housekeeping and alerts: shop's machines have none.
    expect((await createClient(InboxService, transport).listInbox({ categories: [InboxCategory.HOUSEKEEPING, InboxCategory.ALERT] })).items).toEqual([]);

    const [approval, asyncQuestion, blockingQuestion, automation] = inbox.items;
    const { approvals } = await createClient(ApprovalService, transport).listApprovalsByChat({ chatId: CHAT_IDS.cartTotals });
    expect(approval.payload.case === "approval" && approval.payload.value.approvalId).toBe(approvals[0].id);
    const asked = await createClient(QuestionService, transport).listAsyncQuestions({ chatId: CHAT_IDS.cartTotals });
    expect(asyncQuestion.payload.case === "question" && asyncQuestion.payload.value.questionId).toBe(asked.questions[0].questionId);
    const pending = await createClient(QuestionService, transport).listPendingQuestions({ chatId: CHAT_IDS.rateLimit });
    expect(blockingQuestion.payload.case === "question" && blockingQuestion.payload.value.questionId).toBe(pending.questions[0].questionId);
    const { triggers } = await createClient(TriggerService, transport).listTriggers({});
    const nightly = triggers.find((t) => t.id === automation.triggerId)!;
    expect(automation.payload.case === "automationFailing" && automation.payload.value.health).toEqual(nightly.health);
  });

  it("answers the bearer-link reads with obviously fake links", async () => {
    const billing = createClient(BillingService, appTransport());
    const { invoices } = await billing.listCurrentUserInvoices({});
    expect(invoices.length).toBeGreaterThan(0);
    for (const invoice of invoices) {
      for (const url of [invoice.hostedInvoiceUrl, invoice.pdfUrl]) expect(new URL(url).hostname.endsWith(".invalid"), url).toBe(true);
    }
    const { subscription } = await billing.getCurrentUserComputeSubscription({});
    for (const url of JSON.stringify(subscription ?? {}, (_k, v: unknown) => (typeof v === "bigint" ? String(v) : v)).match(/https?:\/\/[^"]+/g) ?? []) expect(new URL(url).hostname.endsWith(".invalid"), url).toBe(true);
  });

  it("answers MCP ListServers with obviously fake config", async () => {
    const { servers } = await createClient(MCPService, appTransport()).listServers({ projectId: PROJECT_IDS.shop });
    expect(servers.length).toBeGreaterThan(0);
    for (const server of servers) {
      if (server.config?.url) expect(new URL(server.config.url).hostname.endsWith(".invalid"), server.config.url).toBe(true);
      for (const value of Object.values(server.config?.headers ?? {})) expect(value).toContain(FAKE_MCP_HEADER);
      for (const entry of server.config?.env ?? []) expect(entry).toContain(FAKE_MCP_HEADER);
    }
  });

  it("names its read-only exceptions by real rpcs it answers", () => {
    const answered = appLayerScenarioHandlers();
    for (const key of APP_LAYER_ANSWERS) {
      expect(METHODS.has(key), key).toBe(true);
      expect(answered[key], key).toBeDefined();
    }
  });
});

describe("the app layer's streams", () => {
  it("end when the call is aborted, and not before", async () => {
    const controller = new AbortController();
    const stream = streamingImpl.streamUserUpdates(create(StreamingService.methods[0].input as never), { signal: controller.signal });
    expect((await stream.next()).done).toBe(false);
    const after = stream.next();
    expect(await Promise.race([after, pendingFor(20)])).toBe("still open");
    controller.abort(new Error("left the page"));
    await expect(after).rejects.toThrow("left the page");
  });

  it("stay open, then close on abort, as Connect routes (the routes path)", async () => {
    const transport = createRouterTransport((router) => router.service(StreamingService, streamingImpl));
    const controller = new AbortController();
    const frames: string[] = [];
    const read = (async () => {
      for await (const event of createClient(StreamingService, transport).streamChatUpdates({ chatId: CHAT_IDS.cartTotals }, { signal: controller.signal })) frames.push(event.event.case ?? "");
    })();
    await pendingFor(30);
    expect(frames).toEqual(["snapshot", "caughtUp"]);
    controller.abort();
    await expect(read).rejects.toThrow();
  });
});

describe("the app layer's data/*.json", () => {
  const FILES: [string, DescMessage, string][] = [
    ["catalog.json", ListProjectsWithAppsResponseSchema, catalog],
    ["attachments/checkout-total.json", GetAttachmentResponseSchema, checkoutTotal],
    ["transcripts/cart-totals.json", ListMessagesResponseSchema, cartTotals],
    ["transcripts/tax-rates.json", ListMessagesResponseSchema, taxRates],
    ["transcripts/stripe-sdk.json", ListMessagesResponseSchema, stripeSdk],
    ["transcripts/load-test.json", ListMessagesResponseSchema, loadTest],
    ["transcripts/sub-agents.json", ListMessagesResponseSchema, subAgents],
  ];

  it.each(FILES)("%s loads strictly", (_name, schema, text) => {
    expectWireSafe(schema, decodeFixtureJson(schema, text));
    // An unknown key is a load error, not a silently dropped field.
    expect(() => decodeFixtureJson(schema, { ...JSON.parse(text), notAField: true })).toThrow(/notAField/);
  });

  it("moves every instant onto the pack clock, and nothing under the harness's", () => {
    const at = (now: number) => packJson(ListMessagesResponseSchema, cartTotals, now).messages[0].createdAt;
    expect(at(DATA_ANCHOR)).toBe(JSON.parse(cartTotals).messages[0].createdAt);
    expect(Date.parse(at(DATA_ANCHOR + HOUR)) - Date.parse(at(DATA_ANCHOR))).toBe(HOUR);
    const shifted = packJson(GetAttachmentResponseSchema, checkoutTotal, DATA_ANCHOR + HOUR);
    expect(timestampMs(shifted.attachment!.createdAt!)).toBe(Date.parse(JSON.parse(checkoutTotal).attachment.createdAt) + HOUR);
    expect(DATA_ANCHOR).toBe(FIXED_NOW);
  });
});

describe("the packs' boundaries", () => {
  const SRC = resolve(dirname(fileURLToPath(import.meta.url)), "../../..");
  const GEN = join(SRC, "gen") + "/";
  const APP_LAYER = [/\/fixtures\/shop\/app\.ts$/, /\/fixtures\/shop\/workspace\.ts$/, /\/fixtures\/shop\/handlers\/reliant\//, /\/fixtures\/shop\/handlers\/(billing|account|serve)\.ts$/];
  const exists = (p: string) => {
    try {
      return readFileSync(p) && true;
    } catch {
      return false;
    }
  };

  /**
   * Every module under src/ that `entry` reaches by a runtime static or
   * dynamic import, mapped to the module that first imported it. Generated
   * code (src/gen: protos, service hooks) imports only other generated code
   * and libraries, never the app layer: it is recorded as reached but not
   * parsed, which is most of the bytes the walk would read.
   */
  function reach(entry: string): Map<string, string> {
    const seen = new Map<string, string>();
    const visit = (file: string, from: string) => {
      if (seen.has(file)) return;
      seen.set(file, from);
      if (file.startsWith(GEN)) return;
      const text = readFileSync(file, "utf8");
      for (const spec of runtimeImports(text, file)) {
        if (!spec.startsWith(".") && !spec.startsWith("@/")) continue;
        const base = spec.startsWith("@/") ? join(SRC, spec.slice(2)) : resolve(dirname(file), spec);
        const target = [base, `${base}.ts`, `${base}.tsx`, join(base, "index.ts"), join(base, "index.tsx")].find(exists);
        if (target && /\.tsx?$/.test(target)) visit(target, file);
      }
    };
    visit(entry, "");
    return seen;
  }

  /** How `file` was reached: the import chain from the entry. */
  const chainTo = (reached: Map<string, string>, file: string) => {
    const chain: string[] = [];
    for (let f = file; f; f = reached.get(f)!) chain.unshift(f.slice(SRC.length + 1));
    return chain.join(" -> ");
  };

  // The walk parses ~400 modules: about 1-2s on an idle host. It timed out at
  // 5s, and then at 30s on a saturated release gate (main 332489f38, a 1174s
  // vitest run): its answer depends on the import graph, never on the clock,
  // so it has no time limit (0). It is synchronous: a limit could only report
  // it late, never stop it.
  it("the console's pack (index.ts, the forge tour's sample in the app) reaches nothing of the app layer", () => {
    const reached = reach(join(SRC, "fixtures/shop/index.ts"));
    expect(reached.size).toBeGreaterThan(10);
    const appLayer = [...reached.keys()].filter((f) => APP_LAYER.some((re) => re.test(f)));
    expect(appLayer.map((f) => chainTo(reached, f))).toEqual([]);
  }, 0);

  function runtimeImports(text: string, file = "module.ts"): string[] {
    // Parse without emitting modules; type-only imports are erased, and
    // comments are not dependency edges.
    const source = createSourceFile(file, text, ScriptTarget.Latest);
    const specs: string[] = [];
    const hasDynamicImports = /\bimport\s*\(/.test(text);
    const collect = (node: Node) => {
      if (isImportDeclaration(node) && !node.importClause?.isTypeOnly && isStringLiteral(node.moduleSpecifier)) {
        const bindings = node.importClause?.namedBindings;
        if (!bindings || !("elements" in bindings) || node.importClause?.name || bindings.elements.some((e) => !e.isTypeOnly)) specs.push(node.moduleSpecifier.text);
      } else if (isExportDeclaration(node) && !node.isTypeOnly && node.moduleSpecifier && isStringLiteral(node.moduleSpecifier)) {
        const clause = node.exportClause;
        if (!clause || !("elements" in clause) || clause.elements.length === 0 || clause.elements.some((e) => !e.isTypeOnly)) specs.push(node.moduleSpecifier.text);
      } else if (isCallExpression(node) && node.expression.kind === SyntaxKind.ImportKeyword && node.arguments[0] && isStringLiteral(node.arguments[0])) {
        specs.push(node.arguments[0].text);
      }
      // Only declarations and dynamic import expressions can add edges.
      // Generated protobuf descriptors have enormous expression trees but
      // no dynamic imports: do not walk every descriptor node for them.
      if (hasDynamicImports) node.forEachChild(collect);
    };
    for (const statement of source.statements) collect(statement);
    return specs;
  }

  it("walks runtime imports and re-exports, not type-only edges or comments", () => {
    expect(runtimeImports(`
      import type { Api } from "./types";
      import { type Other } from "./other-types";
      export type { Shape } from "./shapes";
      export { type Hidden } from "./hidden";
      // import "./comment";
      import "./side-effect";
      import { value, type Metadata } from "./value";
      export { value } from "./export";
      export * from "./all";
      const lazy = import("./lazy");
    `)).toEqual(["./side-effect", "./value", "./export", "./all", "./lazy"]);
  });

  it("follows runtime imports and re-exports, but not erased type imports", () => {
    expect(runtimeImports(`
      import type { A } from "./type-only";
      import { type B } from "./inline-type";
      export type { C } from "./export-type";
      export { type D } from "./inline-export-type";
      import { value } from "./runtime";
      import "./side-effect";
      export { other } from "./re-export";
      export const result = value;
      export const load = () => import("./dynamic");
    `)).toEqual(["./runtime", "./side-effect", "./re-export", "./dynamic"]);
  });

});
