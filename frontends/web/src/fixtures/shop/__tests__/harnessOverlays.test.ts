/**
 * The app pack's named overlays (shop/overlays.ts), each served the way
 * fixture mode serves it: over the app pack, through a read-only fixture
 * transport, with Connect's real serialization.
 */
import { Code, createClient } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { DeployService } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { TestsService } from "@/gen/controlplane/services/tests/v1/tests_pb";
import { BackgroundService } from "@/gen/reliant/v1/background_pb";
import { AgentMessageKind, ChatAccessLevel, ChatActivity, ChatService, UsageLimitWaitReason } from "@/gen/reliant/v1/chat_pb";
import { QuestionService } from "@/gen/reliant/v1/question_pb";
import { DaemonRegistryService, DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { ProjectService } from "@/gen/reliant/v1/project_pb";
import { SettingsService } from "@/gen/reliant/v1/settings_pb";
import { StreamingService } from "@/gen/reliant/v1/streaming_pb";
import { TokenService } from "@/gen/reliant/v1/token_pb";
import { UsageService } from "@/gen/reliant/v1/usage_pb";
import { WaitService, WaitState } from "@/gen/reliant/v1/wait_pb";

import { createFixtureTransport, defineFixturePack } from "../../transport";
import { shopAppPack } from "../app";
import { SHOP_READ_ONLY_MESSAGE } from "../index";
import { PENDING_LIST_CHATS, SHOP_OVERLAYS } from "../overlays";
import { demoNow, resetDemoNowForTests } from "../shopStory";
import { APP_USER, CHAT_IDS, PROJECT_IDS } from "../workspace";

const FIXED_NOW = Date.UTC(2026, 10, 18, 15, 30);

/** A transport serving the app pack with `overlays` on top, as install.ts composes them. */
function served(...overlays: string[]) {
  const app = shopAppPack({ now: FIXED_NOW });
  const pack = defineFixturePack({ name: "test", extends: [app, ...overlays.map((name) => SHOP_OVERLAYS[name]())] });
  return createFixtureTransport({ pack, now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE });
}

beforeEach(() => resetDemoNowForTests());
afterEach(() => {
  delete window.__forgeFixtures;
});

describe("the shop app pack's overlays", () => {
  it("chat-waits: a chat with a met, a timed-out and an open wait; -degraded loses GitHub on the open one", async () => {
    const chatId = "shop-chat-waits";
    expect((await createClient(WaitService, served()).listWaits({ chatId })).waits).toEqual([]);
    const { waits } = await createClient(WaitService, served("chat-waits")).listWaits({ chatId });
    expect(waits.map((w) => w.state)).toEqual([WaitState.OPEN, WaitState.DELIVERED, WaitState.DELIVERED]);
    expect(waits[0].degraded).toBe("");
    const degraded = await createClient(WaitService, served("chat-waits-degraded")).listWaits({ chatId });
    expect(degraded.waits[0].degraded).toBe("github_reconnect_needed");
    const { messages } = await createClient(ChatService, served("chat-waits")).listMessages({ chatId });
    const results = messages.filter((m) => m.sender?.kind === AgentMessageKind.WAIT_RESULT).map((m) => m.id);
    expect(results).toEqual(waits.filter((w) => w.deliveredMessageId).map((w) => w.deliveredMessageId).reverse());
  });

  it("daemons-offline: Alex's machines are there, none is connected", async () => {
    const { daemons } = await createClient(DaemonRegistryService, served("daemons-offline")).listDaemons({});
    expect(daemons.map((d) => d.status)).toEqual([DaemonStatus.DISCONNECTED, DaemonStatus.DISCONNECTED]);
  });

  it("no-daemons: Alex has no machine", async () => {
    expect((await createClient(DaemonRegistryService, served()).listDaemons({})).daemons.length).toBeGreaterThan(0);
    expect((await createClient(DaemonRegistryService, served("no-daemons")).listDaemons({})).daemons).toEqual([]);
  });

  it("tests-unimplemented: every TestsService read answers Unimplemented", async () => {
    const tests = createClient(TestsService, served("tests-unimplemented"));
    await expect(tests.getTestSummary({ project: "shop" })).rejects.toThrow(/TestsService is not served here/);
  });

  it("chat-no-failed-send: the stream's snapshot leaves out the client-only failed send", async () => {
    const first = async (transport: ReturnType<typeof served>) => {
      const abort = new AbortController();
      for await (const event of createClient(StreamingService, transport).streamChatUpdates({ chatId: CHAT_IDS.cartTotals }, { signal: abort.signal })) {
        abort.abort();
        return event.event.case === "snapshot" ? event.event.value.messages.map((m) => m.id) : [];
      }
      return [];
    };
    const all = await first(served());
    const without = await first(served("chat-no-failed-send"));
    expect(all.some((id) => id.startsWith("optimistic-"))).toBe(true);
    expect(without).toEqual(all.filter((id) => !id.startsWith("optimistic-")));
  });

  it("project-selector: Alex's settings plus two pins", async () => {
    const base = await createClient(SettingsService, served()).listSettings({});
    const pinned = await createClient(SettingsService, served("project-selector")).listSettings({});
    expect(pinned.total).toBe(base.total + 1);
    const pins = pinned.settings.find((s) => s.key === "sidebar.projects");
    expect(JSON.parse(pins!.value)).toEqual({ "org-acme": { pinned: [PROJECT_IDS.shop, "app:status-page"] } });
  });

  it("projects-page: the pins, and ledger-worker without code here", async () => {
    const transport = served("projects-page");
    const catalog = await createClient(ProjectService, transport).listProjectsWithApps({});
    expect(catalog.unlinkedApps.map((a) => a.name)).toEqual(["status-page", "ledger-worker"]);
    expect((await createClient(SettingsService, transport).listSettings({})).settings.some((s) => s.key === "sidebar.projects")).toBe(true);
  });

  it("app-code-card: shop deployed from two repositories, held by three projects", async () => {
    const catalog = await createClient(ProjectService, served("app-code-card")).listProjectsWithApps({});
    const shops = catalog.projects.flatMap((row) => row.apps.filter((a) => a.name === "shop").map((a) => a.hosted!));
    expect(shops).toHaveLength(3);
    for (const hosted of shops) {
      expect(hosted.sources.map((s) => s.remote)).toEqual(["github.com/acme/shop", "github.com/alex/shop"]);
      expect(hosted.warning).toMatch(/two repositories/);
    }
  });

  it("empty-reads: an unanswered read is empty (a stream: one empty frame, held open) and noted; a write is still refused", async () => {
    window.__forgeFixtures = { unknown: [] } as never;
    const transport = served("empty-reads");
    expect(await createClient(UsageService, transport).getLLMUsage({})).toBeDefined();
    expect((await createClient(TokenService, transport).listTokens({})).tokens ?? []).toEqual([]);
    const abort = new AbortController();
    for await (const event of createClient(BackgroundService, transport).streamProcessOutput({}, { signal: abort.signal })) {
      expect(event.event.case).toBeUndefined();
      abort.abort();
      break;
    }
    expect((window.__forgeFixtures as unknown as { unknown: string[] }).unknown).toEqual([
      "reliant.v1.UsageService/GetLLMUsage",
      "reliant.v1.TokenService/ListTokens",
      "reliant.v1.BackgroundService/StreamProcessOutput",
    ]);
    // What the pack answers is untouched, and a write is refused, never answered empty.
    expect((await createClient(DaemonRegistryService, transport).listDaemons({})).daemons.length).toBeGreaterThan(0);
    await expect(createClient(ProjectService, transport).touchProject({ projectId: PROJECT_IDS.shop })).rejects.toThrow(SHOP_READ_ONLY_MESSAGE);
  });

  it(`${PENDING_LIST_CHATS}: the chat list never answers until the call is dropped`, async () => {
    const abort = new AbortController();
    const call = createClient(ChatService, served(PENDING_LIST_CHATS)).listChats({}, { signal: abort.signal });
    const outcome = await Promise.race([call.then(() => "answered", () => "failed"), new Promise((r) => setTimeout(() => r("pending"), 50))]);
    expect(outcome).toBe("pending");
    abort.abort();
    await expect(call).rejects.toThrow();
  });

  it("overview-portfolio: more than shop live, its reads across projects answered", async () => {
    const transport = served("overview-portfolio");
    const deploy = createClient(DeployService, transport);
    const envs = (await deploy.listEnvironments({})).environments;
    expect(envs.map((e) => e.project)).toEqual(expect.arrayContaining(["shop", "billing", "mobile-api", "docs"]));
    const billing = envs.find((e) => e.project === "billing")!;
    const status = await deploy.getStatus({ environmentId: billing.id });
    expect(status.deployments.map((d) => d.deployment?.name)).toEqual(["billing-api", "ledger-worker", "invoicer"]);
    const releases = (await deploy.listReleases({ projects: ["billing", "shop"], limit: 50 })).releases;
    expect(new Set(releases.map((r) => r.project))).toEqual(new Set(["billing", "shop"]));
    const portfolio = await createClient(TestsService, transport).getTestPortfolio({ projects: ["billing", "shop", "design-system"] });
    expect(portfolio.projects.map((row) => [row.project, row.hasRuns])).toEqual([["billing", true], ["shop", true], ["design-system", true]]);
    expect(portfolio.totals?.passRateRuns).toBe(portfolio.projects.reduce((sum, row) => sum + row.passRateRuns, 0));
    const catalog = await createClient(ProjectService, transport).listProjectsWithApps({});
    expect(catalog.projects.filter((row) => row.project?.name === "infra").map((row) => row.project?.path)).toEqual(["/home/alex/code/infra", "/home/alex/work/infra"]);
  });

  it("chat-collab-*: one chat as each reader sees it, every human message named", async () => {
    const chatId = "shop-chat-collab";
    const level = async (overlay: string) => {
      const { chat } = await createClient(ChatService, served(overlay)).getChat({ chatId });
      return [chat?.viewerAccess, chat?.accessLevel];
    };
    expect(await level("chat-collab-owner")).toEqual([false, undefined]);
    expect(await level("chat-collab-manage")).toEqual([true, ChatAccessLevel.MANAGE]);
    expect(await level("chat-collab-reply")).toEqual([true, ChatAccessLevel.REPLY]);
    expect(await level("chat-collab-view")).toEqual([true, ChatAccessLevel.VIEW]);
    expect(await level("chat-collab-unset")).toEqual([true, undefined]);

    const { messages } = await createClient(ChatService, served("chat-collab-reply")).listMessages({ chatId });
    expect(messages.filter((m) => m.authorName).map((m) => [m.authorUserId, m.authorName])).toEqual([[undefined, "Jon"], [APP_USER.id, APP_USER.name]]);

    const { questions } = await createClient(QuestionService, served("chat-collab-question")).listPendingQuestions({ chatId });
    expect(questions.map((q) => q.questionId)).toEqual(["sc-collab-q1"]);

    const send = createClient(ChatService, served("chat-collab-funded")).sendMessage({ chatId });
    await expect(send).rejects.toMatchObject({ code: Code.FailedPrecondition });

    // Waiting for the org's accounts: the member reads the reason code alone,
    // the owner who and when as well.
    const member = (await createClient(ChatService, served("chat-collab-waiting")).getChat({ chatId })).chat;
    expect([member?.activity, member?.usageLimitWaitReason, member?.usageLimitProvider, member?.usageLimitResumesAt]).toEqual([
      ChatActivity.WAITING_FOR_USAGE_LIMIT, UsageLimitWaitReason.COLLABORATOR_ORG_ACCOUNTS, undefined, undefined,
    ]);
    const owner = (await createClient(ChatService, served("chat-collab-owner-waiting")).getChat({ chatId })).chat;
    expect(owner?.usageLimitWaitReason).toBe(UsageLimitWaitReason.COLLABORATOR_ORG_ACCOUNTS);
    expect(owner?.usageLimitProvider).toContain("collaborators' messages never use a personal account");
  });
});
