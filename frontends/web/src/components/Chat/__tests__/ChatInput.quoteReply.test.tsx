/**
 * A reply's quote in the project composer (quoteTarget): what is typed stays,
 * dictated words stay, and a blocking question that has the box's place stays
 * open while the box comes back for the quote.
 */

import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { queryClient } from "../../../lib/query-client";

const CHAT_ID = "chat-async";
import type { DictationEvents, DictationSource } from "../../Voice/dictation";
import { quoteInComposer } from "../quoteTarget";

const server = vi.hoisted(() => ({ events: null as DictationEvents | null }));
vi.mock("../../Voice/dictationSource", () => ({
  useCanDictate: () => true,
  openDictation: (events: DictationEvents): DictationSource => {
    server.events = events;
    return { finish: async () => {}, close: () => {}, level: () => 0 };
  },
}));

globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
} as unknown as typeof ResizeObserver;

const { sendAgentMessageMock } = vi.hoisted(() => ({ sendAgentMessageMock: vi.fn() }));

setTransport(
  mockTransport({
    // The server leaves async questions out of the pending list.
    "QuestionService.ListPendingQuestions": { response: { questions: [] } },
    "QuestionService.ListAsyncQuestions": { response: { questions: [] } },
    "QuestionService.ResolveQuestion": { response: {} },
    "ChatService.SendAgentMessage": (req: unknown) => sendAgentMessageMock(req),
  }),
);
vi.mock("../../../lib/toast-manager", () => ({
  toast: { error: vi.fn(), info: vi.fn(), success: vi.fn(), warning: vi.fn() },
}));
vi.mock("../../../hooks/chat-queries", async () => {
  const actual = await vi.importActual<typeof import("../../../hooks/chat-queries")>(
    "../../../hooks/chat-queries",
  );
  return {
    ...actual,
    // The main thread's id is the chat id.
    useChat: () => ({ data: { id: CHAT_ID, workflowId: CHAT_ID }, isLoading: false }),
    getChatFromCache: () => undefined,
    // The composer reads the chat's server-side selection on mount (a GetChat).
    // Unmocked, that request reached the network guard only sometimes: after
    // the test under load, or never (flake: reliant#2366's class).
    useChatSelection: () => ({ data: undefined, isLoading: false }),
  };
});


const NO_PRESETS = { presets: [] as never[], loading: false };
const NO_MODELS = { models: [] as never[] };
const NO_SLASH_COMMANDS: never[] = [];
vi.mock("../../../store/globalDataStore", () => ({
  useModels: () => NO_MODELS,
  useGlobalDataStore: Object.assign(() => undefined, { getState: () => ({ models: [] }) }),
}));
vi.mock("../../Settings/ModelPreferences", () => ({ loadTagModelConfigs: vi.fn().mockResolvedValue({}) }));
vi.mock("../../../hooks/useSlashCommands", () => ({ useSlashCommands: () => NO_SLASH_COMMANDS }));
// The selected workflow has no inputs. One stable result, as React Query
// returns one: a fresh object per render re-derives the params every render.
vi.mock("../../../hooks/workflow-queries", async (importActual) => {
  const NO_DEFINITION = { data: { workflow: undefined, version: 0, status: "complete", validationErrors: [] } };
  return {
    ...(await importActual<typeof import("../../../hooks/workflow-queries")>()),
    fetchWorkflow: vi.fn().mockResolvedValue(NO_DEFINITION.data),
    useWorkflowDefinitionQuery: () => NO_DEFINITION,
  };
});
vi.mock("../../../hooks/preset-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../../hooks/preset-queries")>()),
  usePresetsForWorkflow: () => NO_PRESETS,
  fetchDefaultPresets: vi.fn().mockResolvedValue({}),
}));
vi.mock("../settings", () => ({ ChatSettingsPopover: () => null }));
vi.mock("../WorkflowSelector", () => ({ WorkflowSelector: () => null }));

import { ChatInput } from "../ChatInput";
import { applyQuestionUpdate } from "../../../hooks/question-queries";

function questionEvent(id: string, prompt: string, async: boolean) {
  return {
    update_type: "question" as const,
    question_id: id,
    chat_id: CHAT_ID,
    workflow_id: CHAT_ID,
    thread_id: CHAT_ID,
    step_id: "ask_user",
    status: "pending" as const,
    async,
    tool_call_id: `call-${id}`,
    metadata: JSON.stringify({
      type: "ask_user",
      ...(async ? { async: true } : {}),
      questions: [{ question: prompt, options: [{ label: "Yes", description: "" }] }],
    }),
  };
}

function renderComposer() {
  return render(
    <QueryClientProvider client={queryClient}>
      <ChatInput onSend={vi.fn()} chatId={CHAT_ID} isStreaming={true} />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  queryClient.clear();
  sendAgentMessageMock.mockResolvedValue({ success: true, message: "" });
});
afterEach(() => queryClient.clear());


const box = () => screen.getByTestId<HTMLTextAreaElement>("chat-input");

async function quote(markdown: string) {
  await act(async () => {
    expect(quoteInComposer(CHAT_ID, markdown)).toBe(true);
  });
}

describe("a quote in the composer", () => {
  it("goes below what is typed, with the cursor under it", async () => {
    renderComposer();
    await waitFor(() => expect(box()).toBeInTheDocument());
    fireEvent.change(box(), { target: { value: "Typed so far" } });

    await quote("one\n\ntwo");

    expect(box()).toHaveValue("Typed so far\n\n> one\n>\n> two\n\n");
    await waitFor(() => expect(box()).toHaveFocus());
    expect(box().selectionStart).toBe(box().value.length);
  });

  it("keeps the words being dictated", async () => {
    renderComposer();
    await waitFor(() => expect(box()).toBeInTheDocument());
    fireEvent.change(box(), { target: { value: "" } });
    await act(async () => fireEvent.click(screen.getByTestId("dictate-button")));
    await act(async () => server.events!.onListening());
    await act(async () => server.events!.onWords("spoken words", false));
    expect(box()).toHaveValue("spoken words");

    await quote("one");

    expect(box()).toHaveValue("spoken words\n\n> one\n\n");
  });

  it("brings the box back over a blocking question, which stays open", async () => {
    renderComposer();
    await waitFor(() => expect(box()).toBeInTheDocument());
    fireEvent.change(box(), { target: { value: "" } });
    act(() => applyQuestionUpdate(CHAT_ID, questionEvent("q-blocking", "Ship it?", false)));
    expect(await screen.findByText("Ship it?")).toBeInTheDocument();
    expect(screen.queryByTestId("chat-input")).toBeNull();

    await quote("one");

    expect(box()).toHaveValue("> one\n\n");
    fireEvent.click(screen.getByRole("button", { name: "Answer it" }));
    expect(await screen.findByText("Ship it?")).toBeInTheDocument();
  });

  it("has nowhere to go once the composer is gone", async () => {
    const { unmount } = renderComposer();
    await waitFor(() => expect(box()).toBeInTheDocument());
    unmount();
    expect(quoteInComposer(CHAT_ID, "one")).toBe(false);
  });
});
