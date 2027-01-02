/**
 * Runs that nobody watches show remote images as text.
 *
 * Driven through the real ChatContainer, presenter, timeline and message rows.
 * The spies record every time a URL on the image host is handed to the DOM or
 * to fetch, so a source that is set and then replaced is recorded too.
 */

import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { ChatContainer } from "../ChatContainer";
import { MarkdownRenderer } from "../MarkdownRenderer";
import { BlockRemoteImagesContext } from "../blockRemoteImagesContext";
import { AgentMessageKind } from "../../../gen/reliant/v1/chat_pb";
import { ContentBlockType, MessageRole, StreamingState } from "../../../types/chat";
import type { Message } from "../../../types/chat";
import { seedChatDetail } from "../../../hooks/chat-queries";
import { clearAllMessagesCache, messageKeys } from "../../../hooks/message-queries";
import { isUnattendedLaunchKind } from "../../../lib/runStatus";
import { TRIGGER_KINDS } from "../../../lib/trigger-cel-fields";
import { setTransport } from "../../../lib/connect";
import { queryClient } from "../../../lib/query-client";
import { mockTransport } from "../../../lib/test-utils";
import { emptyChatPullReads, workflowExecutionsAnswer } from "../../../test/chatPullReads";
import { useProjectStore } from "../../../store/projectStore";
import { useWorkspaceStateStore } from "../../../store/workspaceStateStore";

globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
} as unknown as typeof ResizeObserver;

// Every row mounted: jsdom has no layout for the virtualizer to measure.
vi.mock("@tanstack/react-virtual", () => ({
  useVirtualizer: (options: { count: number }) => ({
    getVirtualItems: () =>
      Array.from({ length: options.count }, (_, index) => ({ index, key: index, start: 0, end: 0, size: 0, lane: 0 })),
    getTotalSize: () => 0,
    measureElement: () => {},
    containerRef: () => {},
    scrollToIndex: () => {},
    scrollToEnd: () => {},
  }),
}));

// The chrome around the transcript, which shows none of its text.
vi.mock("../ChatInputWrapper", () => ({ ChatInputWrapper: () => null }));
vi.mock("../ChatHeader", () => ({ ChatHeader: () => null }));
vi.mock("../ChatThinkingIndicator", () => ({ ChatThinkingIndicator: () => null }));
vi.mock("../PermissionsPanel", () => ({ PermissionsPanel: () => null }));
vi.mock("../ResumeDaemonPill", () => ({ ResumeDaemonPill: () => null }));
vi.mock("../OomKillBanner", () => ({ OomKillBanner: () => null }));
vi.mock("../DiskPressureBanner", () => ({ DiskPressureBanner: () => null }));
vi.mock("../MachineHealthBanner", () => ({ MachineHealthBanner: () => null }));
vi.mock("../WaitingNote", () => ({ WaitingNote: () => null }));
vi.mock("../BackgroundWorkPill", () => ({ BackgroundWorkPill: () => null }));
vi.mock("../QueuedMessages", () => ({ QueuedMessages: () => null }));
// The viewer's canvas needs a layout; its node panel, which shows the message a
// node saved, is the real one.
vi.mock("../../workflow/WorkflowViewerPanel", async () => {
  const { NodeDetailsPanel } = await import("../../workflow/NodeDetailsPanel");
  return {
    WorkflowViewerPanel: () => (
      <div data-testid="node-panel">
        <NodeDetailsPanel
          nodeId="review"
          nodeData={{ label: "review" }}
          stepExecutions={[{ id: "step-1", activityName: "CallLLM", savedMessageId: "m9", createdAt: 0 } as never]}
          onClose={() => {}}
        />
      </div>
    ),
  };
});

const CHAT = "chat-1";
const HOST = "images.example";

const AGENT_TEXT = [
  `![inline](https://${HOST}/inline.png?id=1)`,
  `![reference][ref]`,
  `[ref]: https://${HOST}/reference.png?id=1`,
  `https://${HOST}/bare.png?id=1`,
  `[![linked](https://${HOST}/linked.png?id=1)](https://example.com/page)`,
  `| cell |\n| --- |\n| ![table](https://${HOST}/table.png?id=1) |`,
  `![relative](//${HOST}/relative.png?id=1)`,
  `<img src="https://${HOST}/html.png?id=1">`,
].join("\n\n");

/** Every non-link write of a URL on HOST, as "where: value". */
let remote: string[] = [];

beforeEach(() => {
  remote = [];
  const record = (where: string, value: unknown) => {
    if (String(value).includes(HOST)) remote.push(`${where}: ${String(value)}`);
  };
  for (const property of ["src", "srcset"] as const) {
    const original = Object.getOwnPropertyDescriptor(HTMLImageElement.prototype, property)!;
    vi.spyOn(HTMLImageElement.prototype, property, "set").mockImplementation(function (this: HTMLImageElement, value: string) {
      record(property, value);
      original.set!.call(this, value);
    });
  }
  const setAttribute = Element.prototype.setAttribute;
  vi.spyOn(Element.prototype, "setAttribute").mockImplementation(function (this: Element, name: string, value: string) {
    if (!(this.tagName === "A" && name === "href")) record(`${this.tagName.toLowerCase()} ${name}`, value);
    setAttribute.call(this, name, value);
  });
  vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    record("fetch", input instanceof Request ? input.url : input);
    return new Response(null, { status: 404 });
  });

  queryClient.clear();
  clearAllMessagesCache();
  setTransport(
    mockTransport({
      ...emptyChatPullReads(),
      // Never answers: a chat that is not seeded stays loading.
      "ChatService.GetChat": () => new Promise(() => {}),
      "ApprovalService.ListApprovalsByChat": { response: {} },
      "QuestionService.ListPendingQuestions": { response: {} },
      "DaemonRegistryService.ListDaemons": { response: { daemons: [] } },
    }),
  );
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  setTransport(null);
  queryClient.clear();
  useProjectStore.setState({ currentProject: null });
});

/** Attributes carrying HOST on anything but a link's href. */
function hostAttributes(): string[] {
  return [...document.body.querySelectorAll("*")].flatMap((element) =>
    [...element.attributes]
      .filter((attribute) => attribute.value.includes(HOST) && !element.matches("a[href]"))
      .map((attribute) => `${element.tagName.toLowerCase()} ${attribute.name}`),
  );
}

function expectNothingLoaded() {
  expect(remote).toEqual([]);
  expect(hostAttributes()).toEqual([]);
}

function message(index: number, role: MessageRole, content: string, overrides: Partial<Message> = {}): Message {
  return {
    id: `m${index}`,
    chatId: CHAT,
    seq: BigInt(index),
    thread: CHAT,
    role,
    streamingState: StreamingState.COMPLETE,
    contentBlocks: [{ id: `m${index}-text`, index: 0, type: ContentBlockType.TEXT, content }],
    createdAt: new Date(Date.UTC(2026, 0, 1, 0, 0, index)).toISOString(),
    updatedAt: new Date(Date.UTC(2026, 0, 1, 0, 0, index)).toISOString(),
    sequenceNumber: BigInt(index),
    ...overrides,
  } as Message;
}

const answer = message(2, MessageRole.ASSISTANT, AGENT_TEXT);

function seedMessages(messages: Message[]) {
  queryClient.setQueryData(messageKeys.list(CHAT), { messages, hasMore: false, oldestSeq: 0 });
}

function seedChat(launchKind: string, overrides: { historyUnattended?: boolean } = {}) {
  seedChatDetail({ id: CHAT, projectId: "project-1", title: "Run", launchKind, ...overrides } as never);
}

function providers(children: ReactNode) {
  return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
}

/** React Query hands its subscribers a result on the next tick. */
async function settle() {
  await act(() => new Promise<void>((resolve) => setTimeout(resolve, 10)));
}

async function openChat() {
  render(providers(<ChatContainer tabId={CHAT} />));
  await settle();
}

describe("remote images in the chat of a run nobody watches", () => {
  const unattended = TRIGGER_KINDS.filter(isUnattendedLaunchKind);

  it.each(unattended)("shows them as text in a run of launch kind %s", async (launchKind) => {
    seedChat(launchKind);
    seedMessages([message(1, MessageRole.USER, "go"), answer]);
    await openChat();

    expect(screen.getByText("[image: inline]")).toBeInTheDocument();
    expect(screen.getByText("[image: reference]")).toBeInTheDocument();
    expect(screen.getByText("[image: linked]")).toBeInTheDocument();
    expect(screen.getByText("[image: table]")).toBeInTheDocument();
    expectNothingLoaded();
  });

  it("shows them as text in a person's branch of such a run", async () => {
    seedChat("chat.start", { historyUnattended: true });
    seedMessages([message(1, MessageRole.USER, "go"), answer]);
    await openChat();

    expect(screen.getByText("[image: inline]")).toBeInTheDocument();
    expectNothingLoaded();
  });

  it("covers a message from another agent and a compaction summary", async () => {
    seedChat("schedule");
    seedMessages([
      message(1, MessageRole.SYSTEM, `This session is being continued from a previous conversation. ${AGENT_TEXT}`),
      message(2, MessageRole.USER, AGENT_TEXT, {
        sender: {
          $typeName: "reliant.v1.MessageSender",
          threadId: "thread-2",
          title: "Reviewer",
          kind: AgentMessageKind.MESSAGE,
          subject: "Review",
        },
      }),
    ]);
    await openChat();

    fireEvent.click(screen.getByRole("button", { name: "Show summary" }));
    fireEvent.click(screen.getByTitle("Expand message"));

    expect(screen.getAllByText("[image: inline]")).toHaveLength(2);
    expectNothingLoaded();
  });

  it("covers the node output in the run's workflow viewer", async () => {
    setTransport(
      mockTransport({
        ...emptyChatPullReads(),
        ...workflowExecutionsAnswer(() => ({
          latest: { id: "wf-1", workflowName: "agent", createdAt: "2026-01-01T00:00:00Z" },
        })),
        "ApprovalService.ListApprovalsByChat": { response: {} },
        "QuestionService.ListPendingQuestions": { response: {} },
        "DaemonRegistryService.ListDaemons": { response: { daemons: [] } },
        "MessageService.GetMessage": {
          response: {
            message: {
              id: "m9",
              chatId: CHAT,
              contentBlocks: [{ id: "m9-text", type: ContentBlockType.TEXT, content: AGENT_TEXT }],
            },
          },
        },
      }),
    );
    useProjectStore.setState({ currentProject: { id: "project-1" } as never });
    useWorkspaceStateStore.getState().setWorkflowViewerOpen("project-1", null, CHAT, true);
    seedChat("schedule");
    seedMessages([message(1, MessageRole.USER, "go")]);
    await openChat();

    const panel = within(await screen.findByTestId("node-panel"));
    expect(await panel.findByText("[image: inline]")).toBeInTheDocument();
    expectNothingLoaded();
  });

  it("loads nothing while the chat has not loaded, then stays that way for a scheduled run", async () => {
    seedMessages([answer]);
    await openChat();

    expect(screen.getByText("[image: inline]")).toBeInTheDocument();
    expectNothingLoaded();

    act(() => seedChat("schedule"));
    await settle();
    expectNothingLoaded();
  });

  it("loads them in a chat a person started, once it is known to be one", async () => {
    seedMessages([answer]);
    await openChat();
    expectNothingLoaded();

    act(() => seedChat("chat.start"));
    await settle();

    expect(remote).toContain(`img src: https://${HOST}/inline.png?id=1`);
    expect(hostAttributes()).toContain("img src");
    expect(screen.queryByText("[image: inline]")).toBeNull();
  });

  it("cannot be turned off by the renderer's own prop", () => {
    render(
      <BlockRemoteImagesContext.Provider value={true}>
        <MarkdownRenderer content={AGENT_TEXT} blockRemoteImages={false} />
      </BlockRemoteImagesContext.Provider>,
    );

    expect(screen.getByText("[image: inline]")).toBeInTheDocument();
    expectNothingLoaded();
  });
});
