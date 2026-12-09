// Copyright (c) 2026 Reliant Labs

/**
 * AI sessions over ObservabilityService.ListAISessions (the generated mocks'
 * override): a session's turns, calls, tokens, reported cost (never $0 for an
 * unreported one) and failures, opening its traces; the users list, opening a
 * user's sessions; the grouping, failures-only and page in the URL; an empty
 * window; and an older control plane that cannot list them.
 */

import { afterEach, describe, expect, it, vi } from "vitest";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { mockService } from "@reliantlabs/forge-web-runtime/mock-transport";

import { AISessionGrouping, ObservabilityService, type ListAISessionsRequest } from "@/gen/controlplane/services/observability/v1/observability_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport, type MockHandlers } from "@/lib/test-utils";

import { createFixtureApi } from "../../__fixtures__/fixtureApi";
import { ORG_PLACE, renderPanel } from "../../__tests__/obsTestUtils";

vi.mock("uplot", async () => (await import("../../__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@tanstack/react-virtual", async () => (await import("../../__tests__/obsMocks")).obsMocks.virtual());

const NOW = Date.now();

const session = {
  key: "conv-42",
  userId: "u_8812",
  users: 1n,
  conversations: 1n,
  firstSeen: timestampFromMs(NOW - 20 * 60_000),
  lastSeen: timestampFromMs(NOW - 5 * 60_000),
  traces: 3n,
  modelCalls: 6n,
  toolCalls: 4n,
  agentTurns: 3n,
  failed: 1n,
  inputTokens: 12_000n,
  outputTokens: 900n,
  cacheReadTokens: 8_000n,
  costUsd: 0.0421,
  costCalls: 5n,
  models: ["claude-sonnet-5", "gpt-5-mini"],
  modelCount: 2n,
};

const unreported = { ...session, key: "conv-7", userId: "", users: 0n, failed: 0n, costUsd: undefined, costCalls: 0n, models: ["llama-3.3-70b"], modelCount: 1n };

function serveSessions(listAISessions: (req: ListAISessionsRequest) => unknown) {
  setTransport(mockTransport(mockService(ObservabilityService, { listAISessions: (req) => listAISessions(req) as never }) as unknown as MockHandlers));
}

afterEach(() => setTransport(null));

describe("AI sessions", () => {
  it("lists the sessions with their totals, and opens a session's traces", async () => {
    const user = userEvent.setup();
    const asked: ListAISessionsRequest[] = [];
    serveSessions((req) => {
      asked.push(req);
      return { sessions: [session, unreported], nextPageToken: "" };
    });
    const harness = renderPanel(createFixtureApi(), { view: "ai" });
    const row = await screen.findByTestId("obs-ai-session-conv-42");
    expect(asked[0]).toMatchObject({ groupBy: AISessionGrouping.AI_SESSION_GROUPING_CONVERSATION, pageSize: 25 });
    expect(asked[0]!.failedOnly).toBeUndefined();
    expect(row).toHaveTextContent("u_8812");
    expect(row).toHaveTextContent("12.9k");
    expect(row).toHaveTextContent("$0.0421");
    // Five of six calls reported a cost: the figure is partial, and says so.
    expect(row).toHaveTextContent("partial");
    expect(row).toHaveTextContent("claude-sonnet-5, gpt-5-mini");
    // No call reported a cost: never $0.
    const other = screen.getByTestId("obs-ai-session-conv-7");
    expect(other).toHaveTextContent("not reported");
    expect(other).not.toHaveTextContent("$0");
    expect(other).toHaveTextContent("no user id");

    await user.click(within(row).getByTestId("obs-ai-session-open-conv-42"));
    expect(harness.current()).toMatchObject({
      view: "traces",
      f: ["span.attr.gen_ai.conversation.id:conv-42", "span.attr.gen_ai.operation.name:*"],
    });
  });

  it("lists users, and opens a user's sessions or traces", async () => {
    const user = userEvent.setup();
    const asked: ListAISessionsRequest[] = [];
    serveSessions((req) => {
      asked.push(req);
      return { sessions: [{ ...session, key: "u_8812", conversations: 2n }] };
    });
    const harness = renderPanel(createFixtureApi(), { view: "ai", aiBy: "users" });
    const row = await screen.findByTestId("obs-ai-user-u_8812");
    expect(asked[0]!.groupBy).toBe(AISessionGrouping.AI_SESSION_GROUPING_USER);
    expect(row).toHaveTextContent("2");

    await user.click(within(row).getByTestId("obs-ai-user-traces-u_8812"));
    expect(harness.current()).toMatchObject({ view: "traces", f: ["span.attr.user.id:u_8812", "span.attr.gen_ai.operation.name:*"] });
  });

  it("opens a user's sessions in the sessions list, narrowed to the user", async () => {
    const user = userEvent.setup();
    serveSessions(() => ({ sessions: [{ ...session, key: "u_8812" }] }));
    const harness = renderPanel(createFixtureApi(), { view: "ai", aiBy: "users" });
    await user.click(await screen.findByTestId("obs-ai-user-open-u_8812"));
    expect(harness.current()).toMatchObject({ view: "ai", f: ["span.attr.user.id:u_8812"] });
    expect(harness.current().aiBy).toBeUndefined();
  });

  it("keeps the grouping, failures-only and the page in the URL", async () => {
    const user = userEvent.setup();
    const asked: ListAISessionsRequest[] = [];
    serveSessions((req) => {
      asked.push(req);
      return { sessions: [session], nextPageToken: req.pageToken ? "" : "page-2" };
    });
    const harness = renderPanel(createFixtureApi(), { view: "ai" });
    await screen.findByTestId("obs-ai-session-conv-42");
    await user.click(screen.getByTestId("obs-ai-sessions-next"));
    expect(harness.current()).toMatchObject({ cursor: ["page-2"] });
    await screen.findByText("Page 2");
    expect(asked.at(-1)!.pageToken).toBe("page-2");

    // A filter starts again from the first page.
    await user.click(screen.getByTestId("obs-ai-failed-only"));
    expect(harness.current()).toMatchObject({ errors: true });
    expect(harness.current().cursor).toBeUndefined();
    await user.click(screen.getByTestId("obs-ai-by-users"));
    expect(harness.current()).toMatchObject({ aiBy: "users" });
    await vi.waitFor(() => expect(asked.at(-1)).toMatchObject({ failedOnly: true, groupBy: AISessionGrouping.AI_SESSION_GROUPING_USER }));
  });

  it.each(["attribute", "app", "environment"])("resets page two when the %s scope changes", async (control) => {
    const user = userEvent.setup();
    const asked: ListAISessionsRequest[] = [];
    serveSessions((req) => {
      asked.push(req);
      return { sessions: [session], nextPageToken: req.pageToken ? "" : "page-2" };
    });
    const harness = renderPanel(createFixtureApi(), { view: "ai", f: ["span.attr.user.id:u_8812"] }, ORG_PLACE);
    await screen.findByTestId("obs-ai-session-conv-42");
    await user.click(screen.getByTestId("obs-ai-sessions-next"));
    await screen.findByText("Page 2");
    expect(asked.at(-1)!.pageToken).toBe("page-2");
    const before = asked.length;
    if (control === "attribute") {
      await user.click(within(screen.getByTestId("obs-filter-chip")).getByRole("button"));
    } else if (control === "app") {
      await user.click(screen.getByTestId("obs-app-picker"));
      await user.click(screen.getByTestId("obs-app-option-shop"));
    } else {
      await user.click(screen.getByTestId("obs-env-picker"));
      await user.click(screen.getByTestId("obs-env-option-shop/prod"));
    }
    expect(harness.current().cursor).toBeUndefined();
    await vi.waitFor(() => expect(asked.length).toBeGreaterThan(before));
    expect(asked.slice(before).every((req) => req.pageToken === "")).toBe(true);
    await screen.findByText("Page 1");
  });

  it("says when the window has no AI sessions", async () => {
    serveSessions(() => ({ sessions: [] }));
    renderPanel(createFixtureApi(), { view: "ai" });
    expect(await screen.findByTestId("obs-no-data")).toHaveTextContent("No AI sessions");
  });

  it("says an older control plane cannot list them, and points at Traces", async () => {
    setTransport(mockTransport({}));
    renderPanel(createFixtureApi(), { view: "ai" });
    expect(await screen.findByTestId("obs-ai-sessions-unsupported")).toHaveTextContent("can't list AI sessions yet");
  });
});
